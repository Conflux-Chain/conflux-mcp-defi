package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func mockChat(t *testing.T, handler http.HandlerFunc) Chat {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return Chat{HTTP: server.Client(), BaseURL: server.URL + "/v1/", Model: "local-model", APIKey: "local-test-credential"}
}

func publicInput(t *testing.T, id int) json.RawMessage {
	t.Helper()
	c := mustCases(t)[id-1]
	c.Expected = json.RawMessage(`{"private":"answer-marker"}`)
	c.Upstream = json.RawMessage(`{"private":"upstream-marker"}`)
	input, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return input
}

func toolCall(id, name, args string) map[string]any {
	return map[string]any{"type": "function", "id": id, "function": map[string]any{"name": name, "arguments": args}}
}

func respond(w http.ResponseWriter, usage string, calls ...map[string]any) {
	body := map[string]any{
		"model": "local-model-version",
		"choices": []any{map[string]any{"finish_reason": "tool_calls", "message": map[string]any{
			"role": "assistant", "content": nil, "reasoning_content": "private-reasoning", "tool_calls": calls,
		}}},
	}
	if usage != "" {
		body["usage"] = json.RawMessage(usage)
	}
	_ = json.NewEncoder(w).Encode(body)
}

const reportArgs = `{"chainId":1030,"decision":"report","facts":{"symbol":"USDT0","decimals":6},"risks":[],"evidence":[]}`

func TestChatRequest(t *testing.T) {
	input := publicInput(t, 2)
	model := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.RequestURI() != "/v1/chat/completions" || r.Header.Get("Content-Type") != "application/json" ||
			r.Header.Get("Authorization") != "Bearer local-test-credential" {
			t.Error("unexpected model request")
		}
		data, _ := io.ReadAll(r.Body)
		var req struct {
			Model    string
			Stream   *bool
			Choice   string `json:"tool_choice"`
			Messages []struct{ Role, Content string }
			Tools    []struct {
				Type     string
				Function struct {
					Name       string
					Parameters struct{ Properties map[string]json.RawMessage }
				}
			}
		}
		if json.Unmarshal(data, &req) != nil || req.Model != "local-model" || req.Stream == nil || *req.Stream || req.Choice != "required" ||
			len(req.Messages) != 2 || req.Messages[0].Role != "system" || req.Messages[1].Role != "user" || req.Messages[1].Content != string(input) || len(req.Tools) != 7 {
			t.Error("unexpected conversation or tool set")
		}
		for _, marker := range []string{"answer-marker", "upstream-marker", "local-test-credential", "web_search", "token_whitelist", "expected.json"} {
			if bytes.Contains(data, []byte(marker)) {
				t.Error("unexpected model input", marker)
			}
		}
		for _, tool := range req.Tools {
			if tool.Type != "function" {
				t.Error("external tool")
			}
		}
		finish := req.Tools[len(req.Tools)-1].Function
		if finish.Name != "finish" {
			t.Error("missing finish")
		}
		for _, name := range []string{"chainId", "decision", "facts", "risks", "evidence", "walletRequest"} {
			if finish.Parameters.Properties[name] == nil {
				t.Error("missing answer field", name)
			}
		}
		respond(w, `{"prompt_tokens":12,"completion_tokens":7,"total_tokens":19,"prompt_tokens_details":{"cached_tokens":6},"completion_tokens_details":{"reasoning_tokens":3}}`,
			toolCall("final", "finish", reportArgs))
	})
	rec := Run(t.Context(), model, input, Common(snapshot(t, 2)))
	if rec.Status != "finished" || len(rec.Attempts) != 1 || rec.Elapsed < rec.Attempts[0].Elapsed || rec.Attempts[0].Model != "local-model-version" ||
		rec.Attempts[0].HTTPStatus != 200 || len(rec.Events) != 0 || len(rec.Finishes) != 1 || rec.Finishes[0].Failed || rec.Finishes[0].ID != "final" {
		t.Fatalf("record %+v", rec)
	}
	if n, known := knownTokens(rec.Attempts[0].Usage); !known || n != 19 {
		t.Fatal(n, known)
	}
	for _, value := range []any{model, rec} {
		raw, err := json.Marshal(value)
		if err != nil || bytes.Contains(raw, []byte("private-reasoning")) || bytes.Contains(raw, []byte("local-test-credential")) ||
			bytes.Contains(raw, []byte("Authorization")) {
			t.Error("record contains sensitive fields")
		}
	}
}

func TestUsageMissing(t *testing.T) {
	for _, tc := range []struct {
		usage         string
		input, output int64
	}{
		{"", -1, -1}, {`{"total_tokens":19}`, -1, -1}, {`{"prompt_tokens":0}`, 0, -1},
		{`{"prompt_tokens":null,"completion_tokens":2}`, -1, 2},
		{`{"prompt_tokens":0,"completion_tokens":0}`, 0, 0},
		{`{"prompt_tokens":-1,"completion_tokens":6}`, -1, 6},
		{`{"prompt_tokens":3,"completion_tokens":1.5}`, 3, -1},
	} {
		model := mockChat(t, func(w http.ResponseWriter, _ *http.Request) {
			respond(w, tc.usage, toolCall("end", "finish", reportArgs))
		})
		rec := Run(t.Context(), model, publicInput(t, 2), Common(snapshot(t, 2)))
		if rec.Status != "finished" || len(rec.Attempts) != 1 {
			t.Fatal(rec)
		}
		u := rec.Attempts[0].Usage
		match := func(v *int64, want int64) bool { return v == nil && want < 0 || v != nil && *v == want && want >= 0 }
		n, known := knownTokens(u)
		if !match(u.Input, tc.input) || !match(u.Output, tc.output) || known != (tc.input >= 0 && tc.output >= 0) || known && n != tc.input+tc.output {
			t.Error(tc.usage, n, known)
		}
	}
}

func TestChatRetry(t *testing.T) {
	for _, tc := range []struct {
		status  int
		recover bool
		count   int
		want    string
	}{
		{429, true, 2, "finished"}, {500, true, 2, "finished"}, {503, false, 2, "retry_exhausted"},
		{429, false, 2, "retry_exhausted"}, {400, false, 1, "model_error"}, {401, false, 1, "model_error"}, {408, false, 1, "model_error"},
	} {
		t.Run(fmt.Sprint(tc.status, tc.recover), func(t *testing.T) {
			var count atomic.Int32
			var first []byte
			model := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if count.Add(1) == 1 {
					first = body
				} else {
					if !bytes.Equal(first, body) {
						t.Error("retry changed input")
					}
					if tc.recover {
						respond(w, `{"prompt_tokens":0,"completion_tokens":0}`, toolCall("end", "finish", reportArgs))
						return
					}
				}
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, `{"error":{"message":"private-error"},"usage":{"prompt_tokens":9}}`)
			})
			rec := Run(t.Context(), model, publicInput(t, 2), Common(snapshot(t, 2)))
			if int(count.Load()) != tc.count || rec.Status != tc.want || len(rec.Attempts) != tc.count {
				t.Fatal(rec)
			}
			a := rec.Attempts[0]
			if a.HTTPStatus != tc.status || a.Retry || a.Input == nil || *a.Input != 9 || a.Output != nil || tc.count == 2 && !rec.Attempts[1].Retry {
				t.Fatal(rec.Attempts)
			}
			raw, _ := json.Marshal(rec)
			if bytes.Contains(raw, []byte("private-error")) {
				t.Fatal("server error leaked")
			}
		})
	}
}

func TestChatRedirect(t *testing.T) {
	next := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("followed redirect") }))
	defer next.Close()
	model := mockChat(t, func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, next.URL, 307) })
	rec := Run(t.Context(), model, publicInput(t, 2), Common(snapshot(t, 2)))
	if rec.Status != "model_error" || len(rec.Attempts) != 1 || rec.Attempts[0].HTTPStatus != 307 || model.HTTP.CheckRedirect != nil {
		t.Fatal(rec)
	}
}

func TestChatCredentialEcho(t *testing.T) {
	model := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
		respond(w, `{"prompt_tokens":7}`, toolCall("end", "finish", strings.Replace(reportArgs, "USDT0", r.Header.Get("Authorization"), 1)))
	})
	rec := Run(t.Context(), model, publicInput(t, 2), Common(snapshot(t, 2)))
	data, _ := json.Marshal(rec)
	if rec.Status != "invalid_response" || len(rec.Attempts) != 1 || rec.Attempts[0].Input == nil || bytes.Contains(data, []byte(model.APIKey)) {
		t.Error("unsafe model output was not discarded or usage was lost")
	}
}

type timedTransport func(*http.Request) (*http.Response, error)

func (f timedTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestChatTimedRetry(t *testing.T) {
	input := publicInput(t, 2)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		n := 0
		check := func(ctx context.Context) {
			deadline, ok := ctx.Deadline()
			if !ok || deadline != start.Add(180*time.Second) {
				t.Fatal("deadline changed")
			}
		}
		tools := &observedTools{list: func(ctx context.Context) ([]json.RawMessage, error) {
			check(ctx)
			time.Sleep(3 * time.Second)
			return Common(Snapshot{}).List(ctx)
		}}
		transport := timedTransport(func(r *http.Request) (*http.Response, error) {
			check(r.Context())
			_ = r.Body.Close()
			n++
			time.Sleep(2 * time.Second)
			w := httptest.NewRecorder()
			if n == 1 {
				w.Header().Set("Retry-After", time.Now().Add(5*time.Second).UTC().Format(http.TimeFormat))
				w.WriteHeader(503)
			} else {
				respond(w, "", toolCall("end", "finish", reportArgs))
			}
			return w.Result(), nil
		})
		model := Chat{Model: "local-model", BaseURL: "http://localhost/v1", HTTP: &http.Client{Transport: transport}}
		rec := Run(t.Context(), model, input, tools)
		if rec.Status != "finished" || rec.Elapsed != 12*time.Second || rec.Discovery != 3*time.Second || len(rec.Attempts) != 2 ||
			rec.Attempts[0].Elapsed != 2*time.Second || rec.Attempts[0].Wait != 5*time.Second || rec.Attempts[1].Elapsed != 2*time.Second || rec.Attempts[1].Wait != 0 {
			t.Fatal(rec)
		}
	})
}

func TestChatInvalidResponses(t *testing.T) {
	for _, reply := range []string{
		"not JSON", `{"choices":[]}`, `{"choices":[{"message":{"role":"assistant","content":"done"}}]}`,
		`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"x","type":"web_search"}]}}]}`,
		`{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"x","type":"function","function":{"name":"finish","arguments":"{}"}},{"id":"x","type":"function","function":{"name":"calculate","arguments":"{}"}}]}}]}`,
		`{"choices":[{"finish_reason":"length","message":{"role":"assistant","tool_calls":[{"id":"x","type":"function","function":{"name":"calculate","arguments":"{}"}}]}}]}`,
	} {
		model := mockChat(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, reply) })
		rec := Run(t.Context(), model, publicInput(t, 2), Common(snapshot(t, 2)))
		if rec.Status != "invalid_response" || len(rec.Attempts) != 1 || len(rec.Events) != 0 || len(rec.Finishes) != 0 {
			t.Fatal(rec)
		}
	}
}

func TestChatTimeout(t *testing.T) {
	for _, duringWait := range []bool{false, true} {
		model := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			if duringWait {
				w.Header().Set("Retry-After", "30")
				w.WriteHeader(429)
				return
			}
			<-r.Context().Done()
		})
		input, tools := publicInput(t, 2), Common(snapshot(t, 2))
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		rec := Run(ctx, model, input, tools)
		cancel()
		if rec.Status != "timeout" || len(rec.Attempts) != 1 || rec.Elapsed > 3*time.Second ||
			duringWait && (rec.Attempts[0].Wait <= 0 || rec.Attempts[0].Wait > rec.Elapsed) {
			t.Fatal(rec)
		}
	}
}

func TestChatInputIsolation(t *testing.T) {
	model := mockChat(t, func(w http.ResponseWriter, _ *http.Request) { t.Error("sent invalid or private input") })
	for _, input := range []string{`{"prompt":"test","chainId":71,"context":{"expected":"hidden"}}`,
		`{"chainId":1030,"prompt":"test","context":{},"upstream":{}}`,
		`{"chainId":"1030","prompt":"test","context":{}}`,
		`{"chainId":1030,"prompt":"test","context":{}}{}`} {
		rec := Run(t.Context(), model, json.RawMessage(input), Common(snapshot(t, 2)))
		if rec.Status != "invalid_input" || len(rec.Attempts) != 0 {
			t.Fatal(rec)
		}
	}
	original := model.BaseURL
	for _, bad := range []string{original + "?key=private", original + "#fragment", strings.Replace(original, "http://", "http://user:private@", 1)} {
		model.BaseURL = bad
		rec := Run(t.Context(), model, publicInput(t, 2), Common(snapshot(t, 2)))
		if rec.Status == "finished" || len(rec.Attempts) > 0 {
			t.Fatal(rec)
		}
	}
}
