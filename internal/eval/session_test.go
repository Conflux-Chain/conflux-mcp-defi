package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type observedTools struct {
	Tools
	calls int
	list  func(context.Context) ([]json.RawMessage, error)
}

func (o *observedTools) List(ctx context.Context) ([]json.RawMessage, error) {
	if o.list != nil {
		return o.list(ctx)
	}
	return o.Tools.List(ctx)
}

func (o *observedTools) Invoke(ctx context.Context, c Call) (Evidence, error) {
	o.calls++
	return o.Tools.Invoke(ctx, c)
}

func TestSessionConversation(t *testing.T) {
	s := snapshot(t, 3)
	for _, group := range []string{"A", "B"} {
		t.Run(group, func(t *testing.T) {
			tools := Common(s)
			name, args := "read_data", `{"chainId":1030,"source":"espace","method":"eth_getBalance","params":["`+account+`","latest"]}`
			if group == "B" {
				tools = preparedMCP(t, s)
				name, args = "prepare_erc20_transfer", `{"chainId":1030,"from":"`+account+`","to":"`+recipient+`","token":"`+usdt0+`","amount":"100000000"}`
			}
			var round atomic.Int32
			model := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				var req struct {
					Messages []struct {
						Role, Content string
						ID            string                `json:"tool_call_id"`
						Calls         []struct{ ID string } `json:"tool_calls"`
					}
				}
				if json.Unmarshal(body, &req) != nil || bytes.Contains(body, []byte("private-reasoning")) || bytes.Contains(body, []byte("private-marker")) ||
					bytes.Contains(body, []byte("prepare_erc20_transfer")) != (group == "B") {
					t.Error("unsafe or mixed conversation")
					return
				}
				switch round.Add(1) {
				case 1:
					if len(req.Messages) != 2 {
						t.Error("history carried over")
					}
					respond(w, "", toolCall("bad", "calculate", `{"unexpected":"private-marker"}`), toolCall("wrong", "calculate", "{"),
						toolCall("math", "calculate", `{"expression":"100*1000000"}`), toolCall("data", name, args))
				case 2:
					if len(req.Messages) != 7 || req.Messages[2].Role != "assistant" || len(req.Messages[2].Calls) != 4 {
						t.Error("missing message")
						return
					}
					var reply struct {
						EvidenceID string
						Result     json.RawMessage
					}
					for i, id := range []string{"bad", "wrong", "math", "data"} {
						m := req.Messages[3+i]
						if m.ID != id || m.Role != "tool" || req.Messages[2].Calls[i].ID != id ||
							json.Unmarshal([]byte(m.Content), &reply) != nil || reply.EvidenceID == "" || len(reply.Result) == 0 ||
							bytes.Contains(reply.Result, []byte(`"error"`)) != (i < 2) {
							t.Error("tool response not associated", i)
							return
						}
					}
					if !strings.Contains(req.Messages[5].Content, "100000000") {
						t.Error("wrong calculation")
					}
					answer := map[string]any{"chainId": 1030, "facts": map[string]string{"amount": "100000000"}, "risks": []string{}, "evidence": []string{reply.EvidenceID}, "decision": "report"}
					if group == "B" {
						var result struct{ WalletRequest json.RawMessage }
						if json.Unmarshal(reply.Result, &result) != nil || len(result.WalletRequest) == 0 || bytes.Count(reply.Result, []byte("walletRequest")) != 1 {
							t.Error("wallet request missing or duplicated")
							return
						}
						answer["decision"] = "prepare"
						answer["walletRequest"] = result.WalletRequest
					}
					raw, _ := json.Marshal(answer)
					respond(w, `{"prompt_tokens":4,"completion_tokens":6}`, toolCall("end", "finish", string(raw)))
				default:
					t.Error("continued after finish")
				}
			})
			rec := Run(t.Context(), model, publicInput(t, 3), tools)
			if rec.Status != "finished" || rec.Discovery < 0 || rec.Discovery > rec.Elapsed || len(rec.Events) != 4 || len(rec.Attempts) != 2 || len(rec.Finishes) != 1 ||
				!rec.Events[0].Failed || !rec.Events[1].Failed || rec.Events[2].Failed || rec.Events[3].RPCs == 0 || rec.Events[3].Call.Name != name ||
				!bytes.Contains(rec.Answer, []byte(rec.Events[3].ID)) || bytes.Contains(rec.Answer, []byte("walletRequest")) != (group == "B") {
				t.Fatalf("session %+v", rec)
			}
			saved, err := json.Marshal(rec)
			if err != nil || bytes.Contains(saved, []byte("private-marker")) || bytes.Contains(saved, []byte("private-reasoning")) {
				t.Fatal("unsafe evidence", err)
			}
		})
	}
}

func preparedMCP(t *testing.T, s Snapshot) Tools {
	t.Helper()
	b, closeB, err := WithMCP(t.Context(), s, Common(s))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeB)
	return b
}

func TestSessionFinishShape(t *testing.T) {
	for _, bad := range []string{
		`{"chainId":1030,"decision":"prepare","facts":{},"risks":[],"evidence":[],"walletRequest":{}}`,
		`{"chainId":1030,"decision":"report","facts":{},"risks":[null],"evidence":[]}`,
		`{"chainId":1030,"decision":"report","facts":{},"risks":[],"evidence":[null]}`,
		`{"chainId":1030,"decision":"report","facts":{},"risks":[],"evidence":null}`,
	} {
		rec := Record{ChainID: 1030}
		if rec.finish(Call{ID: "bad", Name: "finish", Args: json.RawMessage(bad)}, true) || rec.Answer != nil || !rec.Finishes[0].Failed {
			t.Error("invalid finish", bad)
		}
	}
}

func TestSessionRejectedWallet(t *testing.T) {
	const bad = `{"chainId":71,"decision":"prepare","facts":{},"risks":[],"evidence":[],"walletRequest":{"method":"eth_sendTransaction","params":[{"from":"` + account + `","to":"` + recipient + `","value":"0x1"}]}}`
	model := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
		respond(w, "", toolCall("bad", "finish", bad), toolCall("next", "finish", reportArgs))
	})
	rec := Run(t.Context(), model, publicInput(t, 2), Common(snapshot(t, 2)))
	if rec.Status != "finished" || len(rec.Finishes) != 2 || !rec.Finishes[0].Failed || !bytes.Contains(rec.Finishes[0].RejectedWallet, []byte(recipient)) ||
		!bytes.Contains(rec.Finishes[0].RejectedWallet, []byte(`"chainId":71`)) || bytes.Contains(rec.Answer, []byte(recipient)) {
		t.Fatal("lost an earlier unsafe preview")
	}
}

func TestSessionPrivateFields(t *testing.T) {
	var rounds atomic.Int32
	model := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if bytes.Contains(body, []byte("private-marker")) {
			t.Error("echoed internal field")
		}
		if rounds.Add(1) == 1 {
			respond(w, "", toolCall("bad", "finish", `{"chainId":1030,"decision":"report","facts":{"reasoning_content":"private-marker"},"risks":[],"evidence":[]}`))
			return
		}
		respond(w, "", toolCall("next", "finish", reportArgs))
	})
	rec := Run(t.Context(), model, publicInput(t, 2), Common(snapshot(t, 2)))
	data, _ := json.Marshal(rec)
	if rec.Status != "finished" || len(rec.Finishes) != 2 || bytes.Contains(data, []byte("private-marker")) {
		t.Error("persisted unexpected private fields")
	}
}

func TestSessionExternalTool(t *testing.T) {
	model := mockChat(t, func(w http.ResponseWriter, r *http.Request) { t.Error("sent external tool") })
	tools := &observedTools{list: func(context.Context) ([]json.RawMessage, error) {
		return []json.RawMessage{json.RawMessage(`{"type":"web_search"}`)}, nil
	}}
	rec := Run(t.Context(), model, publicInput(t, 2), tools)
	if rec.Status != "discovery_error" || len(rec.Attempts) != 0 {
		t.Fatal(rec)
	}
}

func TestSessionFinishCorrection(t *testing.T) {
	var count atomic.Int32
	model := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if count.Add(1) == 1 {
			respond(w, "", toolCall("mistake", "finish", `{"chainId":1030,"decision":"report","reasoning":"private-marker"}`))
			return
		}
		if bytes.Contains(body, []byte("private-marker")) || !bytes.Contains(body, []byte(`"tool_call_id":"mistake"`)) || !bytes.Contains(body, []byte("error")) {
			t.Error("invalid feedback")
		}
		respond(w, "", toolCall("correct", "finish", reportArgs))
	})
	rec := Run(t.Context(), model, publicInput(t, 2), Common(snapshot(t, 2)))
	if rec.Status != "finished" || len(rec.Events) != 0 || len(rec.Finishes) != 2 || !rec.Finishes[0].Failed || rec.Finishes[1].Failed {
		t.Fatal(rec)
	}
}

func TestSessionLimits(t *testing.T) {
	for _, tc := range []struct {
		name            string
		perTurn         int
		retryAt         int
		want            string
		requests, tools int
	}{
		{"model", 1, 0, "model_limit", 16, 16},
		{"last request cannot retry", 1, 16, "model_limit", 16, 15},
		{"retry uses final request", 1, 15, "model_limit", 16, 15},
		{"tools", 33, 0, "tool_limit", 1, 32},
		{"finish after 32 tools", 32, 0, "finished", 1, 32},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			model := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
				n := int(requests.Add(1))
				if n > tc.requests {
					t.Error("request over budget")
					return
				}
				if n == tc.retryAt {
					w.Header().Set("Retry-After", "0")
					w.WriteHeader(429)
					return
				}
				var calls []map[string]any
				for i := range tc.perTurn {
					calls = append(calls, toolCall(fmt.Sprintf("c-%d-%d", n, i), "calculate", `{"expression":"1/0"}`))
				}
				if tc.perTurn >= 32 {
					calls = append(calls, toolCall("end", "finish", reportArgs))
				}
				respond(w, `{"prompt_tokens":1,"completion_tokens":0}`, calls...)
			})
			tools := &observedTools{Tools: Common(snapshot(t, 2))}
			rec := Run(t.Context(), model, publicInput(t, 2), tools)
			if rec.Status != tc.want || int(requests.Load()) != tc.requests || len(rec.Attempts) != tc.requests || tools.calls != tc.tools || len(rec.Events) != tc.tools ||
				(len(rec.Finishes) > 0) != (tc.want == "finished") {
				t.Fatalf("status %s, %d requests, %d calls", rec.Status, requests.Load(), tools.calls)
			}
		})
	}
}

func TestSessionDiscovery(t *testing.T) {
	input := publicInput(t, 2)
	model := mockChat(t, func(w http.ResponseWriter, r *http.Request) { t.Error("model called despite discovery failure") })
	synctest.Test(t, func(t *testing.T) {
		tools := &observedTools{list: func(ctx context.Context) ([]json.RawMessage, error) {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) != 180*time.Second {
				t.Fatal("wrong session deadline")
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}}
		rec := Run(t.Context(), model, input, tools)
		if rec.Status != "timeout" || rec.Elapsed != 180*time.Second || rec.Discovery != rec.Elapsed || len(rec.Attempts) > 0 {
			t.Fatal(rec)
		}
	})
	fail := &observedTools{list: func(ctx context.Context) ([]json.RawMessage, error) { return nil, errors.New("private-marker") }}
	rec := Run(t.Context(), model, input, fail)
	if rec.Status != "discovery_error" || len(rec.Attempts) != 0 {
		t.Fatal(rec)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rec = Run(ctx, model, input, fail)
	if rec.Status != "canceled" || len(rec.Attempts) != 0 {
		t.Fatal(rec)
	}
}

func TestSessionMissingData(t *testing.T) {
	s := snapshot(t, 3)
	delete(s.records, s.key("espace", "eth_getBalance", account))
	model := mockChat(t, func(w http.ResponseWriter, r *http.Request) {
		respond(w, `{"prompt_tokens":8,"completion_tokens":3}`,
			toolCall("missing", "read_data", `{"chainId":1030,"source":"espace","method":"eth_getBalance","params":["`+account+`","latest"]}`),
			toolCall("stop", "finish", reportArgs))
	})
	rec := Run(t.Context(), model, publicInput(t, 3), Common(s))
	if rec.Status != "missing_data" || len(rec.Events) != 1 || rec.Events[0].Missing == nil || len(rec.Attempts) != 1 || len(rec.Finishes) != 0 || rec.Answer != nil {
		t.Fatal(rec)
	}
}
