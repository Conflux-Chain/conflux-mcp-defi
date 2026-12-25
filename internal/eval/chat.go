package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Chat is a non-streaming Chat Completions client. Requests never inherit
// cookies or follow redirects, including redirects to the same host.
type Chat struct {
	HTTP    *http.Client `json:"-"`
	BaseURL string       `json:"-"`
	Model   string       `json:"model"`
	APIKey  string       `json:"-"`
}

type chatRequest struct {
	Model      string            `json:"model"`
	Stream     bool              `json:"stream"`
	ToolChoice string            `json:"tool_choice"`
	Tools      []json.RawMessage `json:"tools"`
	Messages   []message         `json:"messages"`
}

type message struct {
	Role    string      `json:"role"`
	Content string      `json:"content,omitempty"`
	Calls   []modelCall `json:"tool_calls,omitempty"`
	CallID  string      `json:"tool_call_id,omitempty"`
}

type modelCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func (c Chat) endpoint() string {
	u, err := url.Parse(c.BaseURL)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" || strings.TrimSpace(c.Model) == "" || strings.ContainsAny(c.APIKey, "\r\n") {
		return ""
	}
	return strings.TrimRight(c.BaseURL, "/") + "/chat/completions"
}

// Chat Completions supports provider-side tools too. Only expose functions
// from the local registry, and reserve finish for the session itself.
func localFunctions(defs []json.RawMessage) bool {
	seen := map[string]bool{"finish": true}
	for _, raw := range defs {
		var d struct {
			Type     string
			Function struct{ Name string }
		}
		if json.Unmarshal(raw, &d) != nil || d.Type != "function" || !functionPattern.MatchString(d.Function.Name) || seen[d.Function.Name] {
			return false
		}
		seen[d.Function.Name] = true
	}
	return true
}

func retryDelay(value string) time.Duration {
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil {
		return max(0, time.Until(when))
	}
	return time.Second
}

// Preserve each valid counter independently, even on an HTTP error. Cached
// and reasoning tokens are already included in the respective counters.
func parseUsage(raw json.RawMessage) Usage {
	var fields struct {
		Input  json.RawMessage `json:"prompt_tokens"`
		Output json.RawMessage `json:"completion_tokens"`
	}
	_ = json.Unmarshal(raw, &fields)
	count := func(v json.RawMessage) *int64 {
		var n *int64
		if json.Unmarshal(v, &n) != nil || n == nil || *n < 0 {
			return nil
		}
		return n
	}
	return Usage{Input: count(fields.Input), Output: count(fields.Output)}
}

var (
	callIDPattern   = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,256}$`)
	functionPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// Read only the action, never the assistant's prose or internal reasoning.
// A truncated or ambiguous turn cannot safely be replayed.
func parseCalls(raw json.RawMessage) []modelCall {
	var choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Role  string      `json:"role"`
			Calls []modelCall `json:"tool_calls"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &choices) != nil || len(choices) != 1 {
		return nil
	}
	choice := choices[0]
	if choice.Message.Role != "assistant" || choice.FinishReason != "" && choice.FinishReason != "tool_calls" && choice.FinishReason != "stop" {
		return nil
	}
	seen := make(map[string]bool)
	for _, call := range choice.Message.Calls {
		if call.Type != "function" || !callIDPattern.MatchString(call.ID) || seen[call.ID] || !functionPattern.MatchString(call.Function.Name) {
			return nil
		}
		seen[call.ID] = true
	}
	return choice.Message.Calls
}

func (c Chat) request(ctx context.Context, endpoint string, payload []byte) (a Attempt, calls []modelCall, delay time.Duration) {
	started := time.Now()
	defer func() { a.Elapsed = time.Since(started) }()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if c.HTTP != nil {
		client.Transport, client.Timeout = c.HTTP.Transport, c.HTTP.Timeout
	}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	a.HTTPStatus = resp.StatusCode
	delay = retryDelay(resp.Header.Get("Retry-After"))
	const maxBody = 4 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	var result struct {
		Model          string `json:"model"`
		Usage, Choices json.RawMessage
	}
	if err != nil || len(data) > maxBody || json.Unmarshal(data, &result) != nil {
		return
	}
	a.Usage = parseUsage(result.Usage)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		calls = parseCalls(result.Choices)
		// Discard echoed credentials before model output can enter a tool,
		// a later turn or a saved record. Keep the cost of this attempt.
		if c.APIKey != "" {
			if strings.Contains(result.Model, c.APIKey) {
				return a, nil, delay
			}
			for _, call := range calls {
				if strings.Contains(call.ID, c.APIKey) || strings.Contains(call.Function.Name, c.APIKey) || strings.Contains(call.Function.Arguments, c.APIKey) {
					return a, nil, delay
				}
			}
		}
		a.Model = result.Model
	}
	return
}

// The same serialized turn is sent once more only for 429 and 5xx. Neither
// the request count nor the deadline resets on a retry.
func (c Chat) next(ctx context.Context, endpoint string, turn chatRequest, r *Record) ([]modelCall, string) {
	payload, err := json.Marshal(turn)
	if err != nil {
		return nil, "invalid_input"
	}
	for retry := false; ; retry = true {
		if len(r.Attempts) >= maxRequests {
			return nil, "model_limit"
		}
		if ctx.Err() != nil {
			return nil, "canceled"
		}
		a, calls, delay := c.request(ctx, endpoint, payload)
		a.Retry = retry
		r.Attempts = append(r.Attempts, a)
		if ctx.Err() != nil {
			return nil, "canceled"
		}
		switch {
		case a.HTTPStatus >= 200 && a.HTTPStatus < 300:
			if len(calls) == 0 {
				return nil, "invalid_response"
			}
			return calls, ""
		case a.HTTPStatus == 429 || a.HTTPStatus >= 500 && a.HTTPStatus <= 599:
			if retry {
				return nil, "retry_exhausted"
			}
			if len(r.Attempts) >= maxRequests {
				return nil, "model_limit"
			}
			start := time.Now()
			select {
			case <-ctx.Done():
			case <-time.After(delay):
			}
			r.Attempts[len(r.Attempts)-1].Wait = time.Since(start)
		default:
			return nil, "model_error"
		}
	}
}
