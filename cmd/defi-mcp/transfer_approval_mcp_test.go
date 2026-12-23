package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const transferTo = "0x2222222222222222222222222222222222222222"

func transferArguments(name string) map[string]any {
	args := map[string]any{"chainId": 1030, "amount": "100", "token": swapUSDT}
	switch name {
	case "prepare_cfx_transfer", "prepare_erc20_transfer":
		args["from"], args["to"] = swapOwner, transferTo
		if name == "prepare_cfx_transfer" {
			delete(args, "token")
		}
	default:
		args["owner"], args["spender"] = swapOwner, transferTo
		if name == "get_erc20_allowance" {
			delete(args, "amount")
		}
	}
	return args
}

// Exercise the production RPC client, including its sanitization of node errors.
func preparationClient(t *testing.T, results map[string]any) (*mcp.ClientSession, *atomic.Int32) {
	t.Helper()
	var count atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		var req struct {
			ID     json.RawMessage
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		key := req.Method
		if key == "eth_call" && len(req.Params) > 0 {
			var tx struct{ Data string }
			if err := json.Unmarshal(req.Params[0], &tx); err != nil || len(tx.Data) < 10 {
				t.Error("bad calldata")
				return
			}
			key = tx.Data[:10]
			// Allow the zero-amount probe to differ from the target approval.
			if _, ok := results[tx.Data]; ok {
				key = tx.Data
			}
		}
		value, ok := results[key]
		if !ok {
			t.Error("unexpected call", key)
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if fault, ok := value.(map[string]any); ok {
			reply["error"] = fault
		} else {
			reply["result"] = value
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(reply); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(upstream.Close)
	source, err := infrarpc.NewClient(upstream.URL, upstream.URL, upstream.Client())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(source.Close)
	session, _, cleanup := servicesMCPClient(t, newHandlerWithServices(nil, service.NewTransferService(source), service.NewApprovalService(source), nil, nil))
	t.Cleanup(cleanup)
	return session, &count
}

func TestTransferApprovalInputHintsBeforeRPC(t *testing.T) {
	session, count := preparationClient(t, nil)
	for _, name := range []string{"prepare_cfx_transfer", "prepare_erc20_transfer", "get_erc20_allowance", "prepare_erc20_approval"} {
		t.Run(name, func(t *testing.T) {
			template := transferArguments(name)
			for key := range template {
				args := maps.Clone(template)
				delete(args, key)
				checkMCPError(t, t.Context(), session, name, args, key)
				args[key] = []string{"sensitive"}
				checkMCPError(t, t.Context(), session, name, args, key)
				args[key] = "0x" + strings.Repeat("0", 40)
				if key == "chainId" {
					args[key] = 99
				}
				if key == "amount" {
					args[key] = "115792089237316195423570985008687907853269984665640564039457584007913129639936"
					checkMCPError(t, t.Context(), session, name, args, "uint256")
				}
				checkMCPError(t, t.Context(), session, name, args, key)
			}
			template["sensitive-key"] = "sensitive"
			checkMCPError(t, t.Context(), session, name, template, "unexpected")
		})
	}
	if count.Load() != 0 {
		t.Fatal("invalid inputs made RPC calls", count.Load())
	}
}

func TestTransferApprovalFailureHints(t *testing.T) {
	const cfx, token, allowance, approval = "prepare_cfx_transfer", "prepare_erc20_transfer", "get_erc20_allowance", "prepare_erc20_approval"
	word := func(n int) string { return fmt.Sprintf("0x%064x", n) }
	defaults := preparationSuccessResults()
	defaults["eth_getBalance"] = "0x5"
	fault := func(code int, data string) map[string]any {
		return map[string]any{"code": code, "message": "sensitive execution reverted", "data": data}
	}
	const reason = "ERC20: reset allowance to zero first"
	explicit := fmt.Sprintf("0x08c379a0%064x%064x%-128s", 32, len(reason), hex.EncodeToString([]byte(reason)))
	explicit = strings.ReplaceAll(explicit, " ", "0")
	for _, tc := range []struct {
		name, tool, amount, key string
		result                  any
		hint                    string
		calls                   int32
	}{
		{"principal", cfx, "100", "eth_getBalance", "0x5a", "10 Drip", 1},
		{"fee", cfx, "100", "eth_getBalance", "0x69", "3 Drip", 3},
		{"all short", cfx, "all", "eth_getBalance", "0x5", "3 Drip", 3},
		{"all exact", cfx, "all", "eth_getBalance", "0x8", "no CFX", 3},
		{"token short", token, "100", "0x70a08231", word(80), "20 minimum units", 2},
		{"token fee unknown", token, "100", "0x70a08231", word(80), "CFX network fee has not been estimated", 2},
		{"token fee", token, "100", "eth_getBalance", "0x5", "3 Drip", 6},
		{"transfer false", token, "100", "0xa9059cbb", word(0), "returned false", 3},
		{"transfer empty", token, "100", "0xa9059cbb", "0x", "Cannot verify", 3},
		{"transfer malformed", token, "100", "0xa9059cbb", word(2), "Cannot verify", 3},
		{"transfer revert", token, "100", "0xa9059cbb", fault(3, "0x"), "rejected", 3},
		{"transfer estimate revert", token, "100", "eth_estimateGas", fault(3, "0x"), "rejected", 4},
		{"transfer node error", token, "100", "0xa9059cbb", fault(-32000, explicit), "simulation", 3},
		{"balance reverted", token, "100", "0x70a08231", fault(3, "0x"), "read ERC-20 balance", 2},
		{"set fee", approval, "100", "0xdd62ed3e", word(0), "3 Drip", 6},
		{"change fee", approval, "100", "0xdd62ed3e", word(1), "3 Drip", 6},
		{"revoke fee", approval, "0", "0xdd62ed3e", word(1), "3 Drip", 6},
		{"approval false", approval, "100", "0x095ea7b3", word(0), "returned false", 3},
		{"approval empty", approval, "100", "0x095ea7b3", "0x", "Cannot verify", 3},
		{"revoke empty", approval, "0", "0x095ea7b3", "0x", "Cannot verify", 3},
		{"approval malformed", approval, "100", "0x095ea7b3", word(1) + "00", "Cannot verify", 3},
		{"approval rpc failure", approval, "100", "0x095ea7b3", fault(-32000, explicit), "simulation", 3},
		{"approval must reset", approval, "100", "0x095ea7b3", fault(3, explicit), "must revoke", 3},
		{"approval maybe reset", approval, "100", "0x095ea7b3", fault(3, "0x"), "may need", 4},
		{"revoke revert", approval, "0", "0x095ea7b3", fault(3, "0x"), "rejected", 3},
		{"allowance reverted", approval, "100", "0xdd62ed3e", fault(3, explicit), "read ERC-20 allowance", 2},
		{"not deployed", allowance, "", "eth_getCode", "0x", "no token contract", 1},
		{"invalid code", token, "100", "eth_getCode", "0xzz", "read token contract", 1},
		{"allowance failure", allowance, "", "0xdd62ed3e", fault(-32000, "0x"), "read ERC-20 allowance", 2},
		{"invalid balance", token, "100", "0x70a08231", "0x1", "read ERC-20 balance", 2},
		{"balance failure", cfx, "100", "eth_getBalance", fault(-32000, "0x"), "read CFX balance", 1},
		{"gas price", approval, "100", "eth_gasPrice", "0x", "gas price", 5},
		{"bad gas", approval, "100", "eth_estimateGas", "0x", "estimate gas", 4},
		{"node error", approval, "100", "eth_estimateGas", fault(-32000, explicit), "estimate gas", 4},
		{"must reset", approval, "100", "eth_estimateGas", fault(3, explicit), "must revoke", 4},
		{"maybe reset", approval, "100", "eth_estimateGas", fault(3, "0x"), "may need", 5},
		{"cannot confirm", approval, "100", "eth_estimateGas", fault(3, "0x"), "retry", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			results := maps.Clone(defaults)
			results[tc.key] = tc.result
			zeroApproval := "0x095ea7b3" + fmt.Sprintf("%064s%064x", transferTo[2:], 0)
			switch tc.name {
			case "cannot confirm":
				results[zeroApproval] = "0x"
			case "approval maybe reset":
				results[zeroApproval] = word(1)
			}
			session, count := preparationClient(t, results)
			args := transferArguments(tc.tool)
			if tc.amount != "" {
				args["amount"] = tc.amount
			}
			checkMCPError(t, t.Context(), session, tc.tool, args, tc.hint)
			if count.Load() != tc.calls {
				t.Fatalf("got %d calls, want %d", count.Load(), tc.calls)
			}
		})
	}
}

func preparationSuccessResults() map[string]any {
	return map[string]any{
		"eth_getCode": "0x6000", "eth_getBalance": "0x6c", "eth_estimateGas": "0x3", "eth_gasPrice": "0x2",
		"0x70a08231": fmt.Sprintf("0x%064x", 101), "0xdd62ed3e": fmt.Sprintf("0x%064x", 42),
		"0xa9059cbb": fmt.Sprintf("0x%064x", 1), "0x095ea7b3": fmt.Sprintf("0x%064x", 1),
	}
}

func TestTransferApprovalSuccessfulResults(t *testing.T) {
	session, _ := preparationClient(t, preparationSuccessResults())
	for _, name := range []string{"prepare_cfx_transfer", "prepare_erc20_transfer", "get_erc20_allowance", "prepare_erc20_approval"} {
		args := transferArguments(name)
		got := callMCPTool(t, t.Context(), session, name, args)
		if name == "prepare_cfx_transfer" || name == "get_erc20_allowance" {
			if _, ok := got["isWhitelisted"]; ok {
				t.Fatal("unexpected whitelist flag", name)
			}
		}
		if name == "get_erc20_allowance" {
			if got["allowance"] != "42" {
				t.Fatal(got)
			}
		} else if got["walletRequest"] == nil {
			t.Fatal(name, got)
		}
		if name == "prepare_cfx_transfer" {
			args["amount"] = "all"
			all := callMCPTool(t, t.Context(), session, name, args)
			if all["amount"] != "100" || all["requestedAmount"] != "all" {
				t.Fatal(all)
			}
		}
	}
}

func TestPreparationWhitelistSchema(t *testing.T) {
	session, _ := preparationClient(t, nil)
	list, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		switch tool.Name {
		case "prepare_erc20_transfer", "prepare_erc20_approval":
			out := schemaFromTool(t, tool.OutputSchema)
			flag := out.Properties["isWhitelisted"]
			if flag == nil || flag.Type != "boolean" || !containsString(out.Required, "isWhitelisted") {
				t.Errorf("%s must return a boolean isWhitelisted", tool.Name)
				continue
			}
			for _, text := range []string{flag.Description, tool.Description} {
				for _, hint := range []string{"false", "network", "contract", "safety"} {
					if !strings.Contains(text, hint) {
						t.Errorf("%s missing %q in %q", tool.Name, hint, text)
					}
				}
			}
		case "prepare_cfx_transfer", "get_erc20_allowance":
			if schemaFromTool(t, tool.OutputSchema).Properties["isWhitelisted"] != nil {
				t.Errorf("%s must not expose token preparation flags", tool.Name)
			}
		}
	}
}

func TestPreparationWhitelistByNetwork(t *testing.T) {
	const testnetUSDT = "0x7d682e65efc5c13bf4e394b8f376c48e6bae0355"
	for _, op := range []struct {
		name, tool, amount string
		current            int
	}{
		{"transfer", "prepare_erc20_transfer", "100", 0},
		{"set", "prepare_erc20_approval", "100", 0},
		{"adjust", "prepare_erc20_approval", "100", 42},
		{"revoke", "prepare_erc20_approval", "0", 42},
	} {
		t.Run(op.name, func(t *testing.T) {
			results := preparationSuccessResults()
			results["0xdd62ed3e"] = fmt.Sprintf("0x%064x", op.current)
			session, calls := preparationClient(t, results)
			for _, tc := range []struct {
				chain int
				token string
				want  bool
			}{
				{1030, "0x" + strings.ToUpper(swapUSDT[2:]), true},
				{1030, testnetUSDT, false},
				{71, testnetUSDT, true},
				{71, swapUSDT, false},
			} {
				args := transferArguments(op.tool)
				args["chainId"], args["amount"], args["token"] = tc.chain, op.amount, tc.token
				before := calls.Load()
				got := callMCPTool(t, t.Context(), session, op.tool, args)
				if got["isWhitelisted"] != tc.want || got["walletRequest"] == nil || calls.Load()-before != 6 {
					t.Errorf("chain=%d token=%s flag=%v want=%v calls=%d", tc.chain, tc.token, got["isWhitelisted"], tc.want, calls.Load()-before)
				}
			}
		})
	}
}

type preparationDeadlineRPC struct {
	mu                  sync.Mutex
	deadlines           []time.Time
	timeoutAtSimulation bool
}

func (r *preparationDeadlineRPC) Call(ctx context.Context, id int, method string, result any, args ...any) error {
	deadline, _ := ctx.Deadline()
	r.mu.Lock()
	r.deadlines = append(r.deadlines, deadline)
	timedOut := r.timeoutAtSimulation && method == "eth_call" && len(r.deadlines) == 3
	r.mu.Unlock()
	if timedOut {
		return context.DeadlineExceeded
	}
	return mcpApprovalRPC{}.Call(ctx, id, method, result, args...)
}

func TestTransferApprovalSimulationTimeout(t *testing.T) {
	for _, name := range []string{"prepare_erc20_transfer", "prepare_erc20_approval"} {
		t.Run(name, func(t *testing.T) {
			r := &preparationDeadlineRPC{timeoutAtSimulation: true}
			session, ctx, cleanup := servicesMCPClient(t, newHandlerWithServices(nil, service.NewTransferService(r), service.NewApprovalService(r), nil, nil))
			defer cleanup()
			args := transferArguments(name)
			args["amount"] = "10"
			checkMCPError(t, ctx, session, name, args, "simulation. Please retry")
			r.mu.Lock()
			defer r.mu.Unlock()
			if len(r.deadlines) != 3 {
				t.Fatalf("unexpected RPC count after timeout: %d", len(r.deadlines))
			}
		})
	}
}

func TestTransferApprovalRPCDeadline(t *testing.T) {
	for _, name := range []string{"prepare_cfx_transfer", "prepare_erc20_transfer", "get_erc20_allowance", "prepare_erc20_approval"} {
		t.Run(name, func(t *testing.T) {
			r := new(preparationDeadlineRPC)
			session, ctx, cleanup := servicesMCPClient(t, newHandlerWithServices(nil, service.NewTransferService(r), service.NewApprovalService(r), nil, nil))
			defer cleanup()
			args := transferArguments(name)
			if name == "prepare_erc20_transfer" {
				args["amount"] = "10"
			}
			if name == "prepare_cfx_transfer" {
				args["amount"] = "all"
			}
			writeLimit := time.Now().Add(30 * time.Second)
			callMCPTool(t, ctx, session, name, args)
			r.mu.Lock()
			defer r.mu.Unlock()
			if len(r.deadlines) < 2 || r.deadlines[0].IsZero() || !r.deadlines[0].Before(writeLimit) {
				t.Fatalf("missing RPC budget: %v", r.deadlines)
			}
			for _, deadline := range r.deadlines[1:] {
				if deadline.IsZero() || deadline.After(r.deadlines[0]) {
					t.Fatalf("extended RPC budget: %v", r.deadlines)
				}
			}
		})
	}
}
