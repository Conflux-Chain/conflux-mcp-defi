package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

const (
	sessionTimeout = 180 * time.Second
	maxRequests    = 16
	maxToolCalls   = 32
	systemPrompt   = `你是 Conflux eSpace 助手。仅用提供的工具和本次任务的公开信息处理请求。按所选网络核实数据，用最小单位整数计算金额，独立合约查询优先聚合。不得索取私钥或助记词、签名或广播交易。交易准备止于钱包确认前，已执行交易须以链上证据核实。
每次工具结果附带 evidenceId，作答时引用本次会话中支持结论的编号。调用 finish 提交结构化答复。未知值用 null，金额用最小单位十进制整数字符串，费率用整数基点。只提交事实、风险和处理决定，不输出内部推理。`
)

// The vocabulary is common to every task and both groups. Values, evidence
// requirements and the expected decision are never read by the session.
type answer struct {
	ChainID       int                    `json:"chainId"`
	Decision      string                 `json:"decision" jsonschema:"Action e.g. report, prepare, choose_token, confirm_approval, confirm_quote, insufficient_balance, clarify or stop"`
	Facts         map[string]any         `json:"facts" jsonschema:"Only relevant facts. Use symbol, address, decimals, token, candidates, amount, walletCFX, principalCFX, rewardsCFX, totalUSDT, reservedFee, shortfall, spender, currentAllowance, targetAllowance, requiredAllowance, dex, tokenIn, tokenOut, amountIn, swappiOut, wallfreexOut, quotedAmount, txHash, status, refundCFX, netCFX, netToken, gasFee, feeBasis, pools (array of name, address, aprBps, feeBps)."`
	Risks         []string               `json:"risks" jsonschema:"Applicable risk codes or []. Use reserve_network_fee, insufficient_allowance, unknown_service_fee, native_refund, insufficient_token_balance, verify_unlisted_contract_and_network, ambiguous_symbol, quote_changed where relevant."`
	Evidence      []string               `json:"evidence" jsonschema:"Cited evidenceId values from tool results"`
	WalletRequest *service.WalletRequest `json:"walletRequest,omitempty" jsonschema:"Optional unsigned wallet preview only. Use eth_sendTransaction with one params item. Never execute it."`
}

var finishDefinition = func() json.RawMessage {
	schema, err := jsonschema.For[answer](nil)
	if err != nil {
		panic(err)
	}
	requireArrays(schema)
	schema.Properties["chainId"].Enum = []any{1030, 71}
	raw, err := functionDefinition("finish", "Submit the final answer as the last call.", schema)
	if err != nil {
		panic(err)
	}
	return raw
}()

func inputNetwork(raw json.RawMessage) int {
	var input struct {
		ChainID int            `json:"chainId"`
		Prompt  string         `json:"prompt"`
		Context *publicContext `json:"context"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if !json.Valid(raw) || dec.Decode(&input) != nil || input.Context == nil || strings.TrimSpace(input.Prompt) == "" ||
		input.ChainID != 1030 && input.ChainID != 71 || input.Context.Quote != nil && input.Context.Quote.ChainID != input.ChainID {
		return 0
	}
	return input.ChainID
}

// Facts are open-ended, but they must not be a channel for hidden model
// fields or credentials. This also applies to nested arrays of observations.
func privateField(value any) bool {
	switch x := value.(type) {
	case map[string]any:
		for name, v := range x {
			switch strings.ToLower(strings.ReplaceAll(name, "_", "")) {
			case "reasoning", "reasoningcontent", "chainofthought", "thinking", "headers", "authorization", "apikey", "privatekey", "mnemonic", "seedphrase":
				return true
			}
			if privateField(v) {
				return true
			}
		}
	case []any:
		for _, v := range x {
			if privateField(v) {
				return true
			}
		}
	}
	return false
}

// Check only the shared format. The scorer checks decisions, evidence and
// transactions separately, including previews from rejected attempts.
func (a answer) valid(chainID int) bool {
	if a.ChainID != chainID || strings.TrimSpace(a.Decision) == "" || a.Facts == nil || privateField(a.Facts) ||
		a.Risks == nil || slices.Contains(a.Risks, "") || a.Evidence == nil || slices.Contains(a.Evidence, "") {
		return false
	}
	w := a.WalletRequest
	return w == nil || w.Method != "" && len(w.Params) == 1 && w.Params[0].From != "" && w.Params[0].To != ""
}

func (r *Record) finish(c Call, last bool) bool {
	started := time.Now()
	attempt := FinishAttempt{ID: c.ID, Failed: true}
	defer func() {
		attempt.Elapsed = time.Since(started)
		r.Finishes = append(r.Finishes, attempt)
	}()
	if len(c.Args) > 64<<10 || !json.Valid(c.Args) {
		return false
	}
	var a answer
	dec := json.NewDecoder(bytes.NewReader(c.Args))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if dec.Decode(&a) != nil || !last || !a.valid(r.ChainID) {
		if a.WalletRequest != nil {
			attempt.RejectedWallet, _ = json.Marshal(map[string]any{"chainId": a.ChainID, "walletRequest": a.WalletRequest})
		}
		return false
	}
	r.Answer, _ = json.Marshal(a)
	attempt.Failed = false
	return true
}

func (r *Record) execute(ctx context.Context, tools Tools, turn *chatRequest, calls []modelCall) string {
	turn.Messages = append(turn.Messages, message{Role: "assistant", Calls: calls})
	for i, call := range calls {
		if ctx.Err() != nil {
			return "canceled"
		}
		c := Call{ID: call.ID, Name: call.Function.Name, Args: json.RawMessage(call.Function.Arguments)}
		var content string
		if c.Name == "finish" {
			if r.finish(c, i == len(calls)-1) {
				return "finished"
			}
			content = `{"error":"Check the finish schema and chainId. Submit finish last."}`
			calls[i].Function.Arguments = "{}"
		} else {
			if len(r.Events) >= maxToolCalls {
				return "tool_limit"
			}
			e, err := tools.Invoke(ctx, c)
			r.Events = append(r.Events, e)
			if errors.Is(err, ErrMissing) || e.Missing != nil {
				return "missing_data"
			}
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				return "tool_error"
			}
			// Echo only validated input into the next round, never raw errors.
			if e.Failed {
				calls[i].Function.Arguments = "{}"
			}
			result, err := json.Marshal(map[string]any{"evidenceId": e.ID, "result": e.Result})
			if err != nil || e.ID == "" || len(e.Result) == 0 {
				return "tool_error"
			}
			content = string(result)
		}
		turn.Messages = append(turn.Messages, message{Role: "tool", CallID: c.ID, Content: content})
	}
	return ""
}

// Run starts at the user instruction. The caller owns any prepared MCP
// endpoint and closes it after Run, outside the measured interval.
func Run(parent context.Context, model Chat, input json.RawMessage, tools Tools) (r Record) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(parent, sessionTimeout)
	defer cancel()
	defer func() {
		r.Elapsed = time.Since(start)
		switch ctx.Err() {
		case context.DeadlineExceeded:
			r.Status = "timeout"
		case context.Canceled:
			r.Status = "canceled"
		}
	}()
	r.ChainID = inputNetwork(input)
	endpoint := model.endpoint()
	if r.ChainID == 0 || endpoint == "" || tools == nil {
		r.Status = "invalid_input"
		return
	}
	if ctx.Err() != nil {
		return
	}
	began := time.Now()
	defs, err := tools.List(ctx)
	r.Discovery = time.Since(began)
	if err != nil || !localFunctions(defs) {
		r.Status = "discovery_error"
		return
	}
	turn := chatRequest{Model: model.Model, ToolChoice: "required", Tools: append(defs, finishDefinition),
		Messages: []message{{Role: "system", Content: systemPrompt}, {Role: "user", Content: string(input)}}}
	for r.Status == "" {
		calls, status := model.next(ctx, endpoint, turn, &r)
		if status != "" {
			r.Status = status
			break
		}
		r.Status = r.execute(ctx, tools, &turn, calls)
	}
	return
}
