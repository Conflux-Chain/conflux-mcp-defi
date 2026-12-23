package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

func servicesMCPClient(t *testing.T, handler http.Handler) (*mcp.ClientSession, context.Context, func()) {
	t.Helper()
	server := httptest.NewServer(handler)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	if err != nil {
		cancel()
		server.Close()
		t.Fatal(err)
	}
	return session, ctx, func() {
		_ = session.Close()
		cancel()
		server.Close()
	}
}

func swapMCPClient(t *testing.T) (*mcp.ClientSession, context.Context, func()) {
	t.Helper()
	return newMCPSwapRPC(t).connect(t)
}

const (
	swapUSDT  = "0xfe97e85d13abd9c1c33384e796f10b73905637ce"
	swapOwner = "0x1111111111111111111111111111111111111111"
)

// Simulate one mainnet WCFX/USDT pool. State changes only when the test
// explicitly advances it, never when the approval is prepared.
type mcpSwapRPC struct {
	d               swappi.Deployment
	batch           abi.Method
	calls           atomic.Int32
	approved        atomic.Bool
	approvedSpender atomic.Pointer[common.Address]
	funds           int64
	fault           string
}

func newMCPSwapRPC(t *testing.T) *mcpSwapRPC {
	t.Helper()
	batch, err := abi.JSON(strings.NewReader(`[{
		"type":"function","name":"aggregate3",
		"inputs":[{"type":"tuple[]","components":[{"name":"target","type":"address"},{"name":"allowFailure","type":"bool"},{"name":"callData","type":"bytes"}]}],
		"outputs":[{"type":"tuple[]","components":[{"name":"success","type":"bool"},{"name":"returnData","type":"bytes"}]}]
	}]`))
	if err != nil {
		t.Fatal(err)
	}
	d, err := swappi.DeploymentFor(1030)
	if err != nil {
		t.Fatal(err)
	}
	return &mcpSwapRPC{d: d, batch: batch.Methods["aggregate3"]}
}

func (r *mcpSwapRPC) connect(t *testing.T) (*mcp.ClientSession, context.Context, func()) {
	t.Helper()
	c := swappi.NewClient(r)
	if err := c.Refresh(t.Context(), 1030); err != nil {
		t.Fatal(err)
	}
	r.calls.Store(0)
	return servicesMCPClient(t, newHandlerWithServices(nil, service.NewTransferService(r), service.NewApprovalService(r),
		service.NewSwapService(c, nil, r), service.NewTransactionService(r)))
}

func (r *mcpSwapRPC) Call(_ context.Context, id int, method string, result any, args ...any) error {
	r.calls.Add(1)
	if id != 1030 {
		return errors.New("unexpected chain")
	}
	var raw string
	switch method {
	case "eth_chainId":
		raw = "0x406"
	case "eth_getCode":
		raw = "0x6000"
	case "eth_getBlockByNumber":
		block := fmt.Sprintf(`{"number":"0x10","hash":"%s","timestamp":"0x%x"}`, common.HexToHash("0x10"), time.Now().Unix())
		return json.Unmarshal([]byte(block), result)
	case "eth_call":
		payload, err := json.Marshal(args[0])
		if err != nil {
			return err
		}
		var tx service.WalletTransaction
		if err := json.Unmarshal(payload, &tx); err != nil {
			return err
		}
		switch tx.Data[:10] {
		case "0xc45a0155":
			raw = common.BytesToHash(r.d.Factory[:]).Hex()
		case "0xad5c4648":
			raw = common.BytesToHash(r.d.WCFX[:]).Hex()
		case "0x82ad56cb":
			data, err := r.aggregate(hexutil.MustDecode(tx.Data)[4:])
			if err != nil {
				return err
			}
			raw = hexutil.Encode(data)
		case "0xd06ca61f":
			if r.fault == "quote" {
				return errors.New("sensitive upstream failure")
			}
			amount := 998
			if r.approved.Load() {
				amount = 999
			}
			raw = fmt.Sprintf("0x%064x%064x%064x%064x", 32, 2, 1000, amount)
		case "0x1f00ca74":
			raw = fmt.Sprintf("0x%064x%064x%064x%064x", 32, 2, 223, 100)
		case "0x70a08231":
			raw = fmt.Sprintf("0x%064x", max(1000, r.funds))
			if r.fault == "balance" {
				raw = fmt.Sprintf("0x%064x", 999)
			}
		case "0x095ea7b3":
			raw = fmt.Sprintf("0x%064x", 1)
		case "0xdd62ed3e":
			if r.fault == "allowance" {
				return errors.New("sensitive allowance error")
			}
			raw = fmt.Sprintf("0x%064x", 42)
			granted := r.approvedSpender.Load()
			if r.approved.Load() || granted != nil && strings.HasSuffix(tx.Data, fmt.Sprintf("%064x", granted.Big())) {
				raw = fmt.Sprintf("0x%064x", max(1000, r.funds))
			}
		default:
			return errors.New("unrecognized eth_call")
		}
	case "eth_getBalance":
		raw = "0x100000"
	case "eth_estimateGas":
		raw = "0x5208"
	case "eth_gasPrice":
		raw = "0x2"
	default:
		return errors.New("unexpected method")
	}
	return json.Unmarshal([]byte(`"`+raw+`"`), result)
}

func (r *mcpSwapRPC) aggregate(data []byte) ([]byte, error) {
	type call struct {
		Target       common.Address
		AllowFailure bool
		CallData     []byte
	}
	type result struct {
		Success    bool
		ReturnData []byte
	}
	values, err := r.batch.Inputs.Unpack(data)
	if err != nil {
		return nil, err
	}
	calls := *abi.ConvertType(values[0], new([]call)).(*[]call)
	results := make([]result, len(calls))
	pair := common.HexToAddress("0x1234")
	for i, c := range calls {
		switch c.Target {
		case r.d.Factory:
			var addr common.Address
			if common.BytesToAddress(c.CallData[4:36]) == r.d.WCFX && common.BytesToAddress(c.CallData[36:]) == common.HexToAddress(swapUSDT) {
				addr = pair
			}
			results[i] = result{true, common.LeftPadBytes(addr[:], 32)}
		case pair:
			wcfx := 2000
			if r.approved.Load() {
				wcfx = 2002
			}
			results[i] = result{true, common.FromHex(fmt.Sprintf("%064x%064x%064x", wcfx, 1000, 0))}
		default:
			return nil, errors.New("unexpected pool")
		}
	}
	return r.batch.Outputs.Pack(results)
}

type deadlineRPC struct {
	*mcpSwapRPC
	mu        sync.Mutex
	deadlines []time.Time
}

func (r *deadlineRPC) Call(ctx context.Context, id int, method string, result any, args ...any) error {
	deadline, _ := ctx.Deadline()
	r.mu.Lock()
	r.deadlines = append(r.deadlines, deadline)
	r.mu.Unlock()
	if id == 71 {
		return mcpStatusRPC{}.Call(ctx, id, method, result, args...)
	}
	return r.mcpSwapRPC.Call(ctx, id, method, result, args...)
}

func TestSwapAndStatusRPCDeadlines(t *testing.T) {
	rpc := &deadlineRPC{mcpSwapRPC: newMCPSwapRPC(t)}
	client := swappi.NewClient(rpc)
	if err := client.Refresh(t.Context(), 1030); err != nil {
		t.Fatal(err)
	}
	session, ctx, cleanup := servicesMCPClient(t, newHandlerWithServices(nil, nil, nil,
		service.NewSwapService(client, nil, rpc), service.NewTransactionService(rpc)))
	defer cleanup()
	call := func(name string, args any) map[string]any {
		t.Helper()
		rpc.mu.Lock()
		rpc.deadlines = nil
		rpc.mu.Unlock()
		writeDeadline := time.Now().Add(30 * time.Second)
		got := callMCPTool(t, ctx, session, name, args)
		rpc.mu.Lock()
		defer rpc.mu.Unlock()
		// All reads share one budget, shorter than the HTTP server's write timeout.
		if len(rpc.deadlines) < 2 || rpc.deadlines[0].IsZero() || !rpc.deadlines[0].Before(writeDeadline) {
			t.Errorf("%s missing bounded RPC deadline: %v", name, rpc.deadlines)
			return got
		}
		for _, deadline := range rpc.deadlines {
			if deadline.IsZero() || deadline.After(rpc.deadlines[0]) {
				t.Errorf("%s renewed RPC budget: %v", name, rpc.deadlines)
				break
			}
		}
		return got
	}
	quoted := call("quote_swap", map[string]any{"chainId": 1030, "tokenIn": "CFX", "tokenOut": swapUSDT, "amountOut": "100"})
	call("prepare_swap", map[string]any{"chainId": 1030, "from": swapOwner, "quote": singleOffer(t, quoted)["quote"], "slippageBps": 50})
	call("get_transaction_status", map[string]any{"chainId": 71, "txHash": common.HexToHash("0x1").Hex()})
}

func TestSwapAndStatusToolSchemas(t *testing.T) {
	session, ctx, cleanup := swapMCPClient(t)
	defer cleanup()
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]*mcp.Tool{}
	for _, tool := range list.Tools {
		if tools[tool.Name] != nil {
			t.Fatalf("duplicate tool %q", tool.Name)
		}
		tools[tool.Name] = tool
	}
	for _, tc := range []struct {
		name             string
		required, output []string
	}{
		{"quote_swap", []string{"chainId", "tokenIn", "tokenOut"}, []string{"chainId", "quotes", "failures"}},
		{"prepare_swap", []string{"chainId", "from", "quote", "slippageBps"}, []string{"chainId", "quote", "warnings", "status", "approvalArgs", "walletRequest"}},
		{"get_transaction_status", []string{"chainId", "txHash"}, []string{"chainId", "txHash", "from", "status", "confirmations", "networkFee", "assetChanges", "erc20ChangesUnknownReason"}},
	} {
		tool := tools[tc.name]
		if tool == nil || tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("missing read-only tool %q", tc.name)
			continue
		}
		input := schemaFromTool(t, tool.InputSchema)
		for _, key := range tc.required {
			if !slices.Contains(input.Required, key) || input.Properties[key] == nil {
				t.Errorf("%q must require %q", tc.name, key)
			}
		}
		if id := input.Properties["chainId"]; id == nil || id.Type != "integer" || len(id.Enum) != 2 ||
			!slices.Contains(id.Enum, 1030.0) || !slices.Contains(id.Enum, 71.0) {
			t.Errorf("unexpected chainId schema for %q: %+v", tc.name, id)
		}
		if tc.name == "prepare_swap" {
			bps := input.Properties["slippageBps"]
			if bps == nil || bps.Type != "integer" || bps.Minimum == nil || *bps.Minimum != 0 || bps.Maximum == nil || *bps.Maximum != 5000 || bps.Default != nil {
				t.Errorf("unexpected slippageBps schema: %+v", bps)
			}
		}
		output := schemaFromTool(t, tool.OutputSchema)
		for _, key := range tc.output {
			if output.Properties[key] == nil {
				t.Errorf("%q output missing %q", tc.name, key)
			}
		}
		if tc.name != "get_transaction_status" {
			quote := output.Properties["quote"]
			if tc.name == "quote_swap" {
				list := output.Properties["quotes"]
				if list == nil || list.Items == nil {
					t.Fatal("quotes schema missing")
				}
				quote = list.Items.Properties["quote"]
			}
			if quote == nil || len(quote.OneOf) != 2 || !slices.Contains(quote.Required, "chainId") {
				t.Errorf("%q must describe one fixed amount and its network in the returned quote", tc.name)
			}
		}
	}
}

func callMCPTool(t *testing.T, ctx context.Context, session *mcp.ClientSession, name string, args any) map[string]any {
	t.Helper()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || len(res.Content) != 1 {
		t.Fatalf("%s result=%+v err=%v", name, res, err)
	}
	block, ok := res.Content[0].(*mcp.TextContent)
	if !ok || res.IsError {
		t.Fatalf("%s unexpected content: %+v", name, block)
	}
	var got map[string]any
	decoder := json.NewDecoder(strings.NewReader(block.Text))
	decoder.UseNumber()
	if !json.Valid([]byte(block.Text)) || decoder.Decode(&got) != nil || !reflect.DeepEqual(got, res.StructuredContent) {
		t.Fatalf("%s text and structured content differ: %s / %+v", name, block.Text, res.StructuredContent)
	}
	return got
}

func checkMCPError(t *testing.T, ctx context.Context, session *mcp.ClientSession, name string, args any, hint string) {
	t.Helper()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil || !res.IsError || len(res.Content) != 1 || res.StructuredContent != nil {
		t.Fatalf("%s expected tool error: result=%+v err=%v", name, res, err)
	}
	block, ok := res.Content[0].(*mcp.TextContent)
	if !ok || !strings.Contains(block.Text, hint) || strings.Contains(block.Text, "sensitive") || strings.Contains(block.Text, "walletRequest") || strings.Contains(block.Text, "validating") {
		t.Errorf("%s expected sanitized error with %q, got %+v", name, hint, block)
	}
}

func TestSwapRejectsMissingAmount(t *testing.T) {
	session, ctx, cleanup := swapMCPClient(t)
	defer cleanup()
	got, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "quote_swap", Arguments: map[string]any{
			"chainId": 1030, "tokenIn": "CFX", "tokenOut": "0xfe97e85d13abd9c1c33384e796f10b73905637ce",
		},
	})
	if err != nil || !got.IsError {
		t.Fatalf("result=%v err=%v", got, err)
	}
}

func swapQuoteArgs() map[string]any {
	return map[string]any{"chainId": 1030, "tokenIn": swapUSDT, "tokenOut": "CFX", "amountIn": "1000"}
}

func TestSwapValidationBeforeRPC(t *testing.T) {
	r := newMCPSwapRPC(t)
	session, ctx, cleanup := r.connect(t)
	defer cleanup()
	for _, tc := range []struct {
		field string
		value any
		hint  string
	}{
		{"chainId", 1, "chainId"}, {"chainId", "sensitive", "chainId"}, {"chainId", "1030", "chainId"},
		{"tokenIn", "sensitive", "tokenIn"}, {"tokenOut", common.Address{}.Hex(), "tokenOut"},
		{"amountIn", "0", "amount"}, {"amountIn", 5, "amount"}, {"amountIn", "-1", "amount"},
		{"amountIn", strings.Repeat("9", 78), "amount"}, {"amountIn", nil, "amount"},
		{"amountOut", "1", "amount"}, {"amountOut", "", "amount"}, {"amountOut", nil, "amount"},
		{"sensitive", "sensitive", "chainId"}, {"data", "sensitive", "chainId"},
	} {
		args := swapQuoteArgs()
		args[tc.field] = tc.value
		checkMCPError(t, ctx, session, "quote_swap", args, tc.hint)
	}
	args := swapQuoteArgs()
	delete(args, "chainId")
	checkMCPError(t, ctx, session, "quote_swap", args, "chainId")
	delete(args, "amountIn")
	args["chainId"] = 1030
	checkMCPError(t, ctx, session, "quote_swap", args, "amount")
	q := swapQuoteArgs()
	q["dex"], q["quotedAmount"] = "swappi", "998"
	prepare := map[string]any{"chainId": 1030, "from": swapOwner, "quote": q, "slippageBps": 50}
	for _, value := range []any{"", nil, "other", 1} {
		invalid := swapQuoteArgs()
		invalid["dex"] = value
		checkMCPError(t, ctx, session, "quote_swap", invalid, "dex")
	}
	for _, value := range []any{"", nil, "other", "all", 0} {
		invalid := maps.Clone(q)
		if value == nil {
			delete(invalid, "dex")
		} else {
			invalid["dex"] = value
		}
		args := maps.Clone(prepare)
		args["quote"] = invalid
		checkMCPError(t, ctx, session, "prepare_swap", args, "dex")
	}
	for _, field := range []string{"path", "blockHash", "blockNumber", "routes", "data"} {
		invalid := maps.Clone(q)
		invalid[field] = "sensitive"
		args := maps.Clone(prepare)
		args["quote"] = invalid
		checkMCPError(t, ctx, session, "prepare_swap", args, "quote")
	}
	duplicate := maps.Clone(prepare)
	duplicate["dex"] = "swappi"
	checkMCPError(t, ctx, session, "prepare_swap", duplicate, "dex")
	for _, field := range []string{"chainId", "slippageBps"} {
		args := maps.Clone(prepare)
		delete(args, field)
		checkMCPError(t, ctx, session, "prepare_swap", args, field)
	}
	for _, value := range []any{nil, "sensitive", true, -1, 5001, json.Number("1.5")} {
		args := maps.Clone(prepare)
		args["slippageBps"] = value
		checkMCPError(t, ctx, session, "prepare_swap", args, "slippageBps")
	}
	for _, field := range []string{"from", "router", "spender", "to", "data", "recipient"} {
		args := maps.Clone(prepare)
		args[field] = "sensitive"
		checkMCPError(t, ctx, session, "prepare_swap", args, "from")
	}
	for _, value := range []any{"1", "", nil} {
		quote := maps.Clone(q)
		quote["amountOut"] = value
		prepare["quote"] = quote
		checkMCPError(t, ctx, session, "prepare_swap", prepare, "quote")
	}
	delete(q, "amountIn")
	prepare["quote"] = q
	checkMCPError(t, ctx, session, "prepare_swap", prepare, "quote")
	q["amountIn"], q["data"] = "1000", "sensitive"
	checkMCPError(t, ctx, session, "prepare_swap", prepare, "quote")
	if got := r.calls.Load(); got != 0 {
		t.Fatalf("%d RPC calls before validation", got)
	}
}

func TestSwapApprovalAndRetryOverStreamableHTTP(t *testing.T) {
	r := newMCPSwapRPC(t)
	session, ctx, cleanup := r.connect(t)
	defer cleanup()
	quoted := callMCPTool(t, ctx, session, "quote_swap", swapQuoteArgs())
	offer := singleOffer(t, quoted)
	q := offer["quote"].(map[string]any)
	if quoted["chainId"] != json.Number("1030") || q["dex"] != "swappi" || q["quotedAmount"] != "998" || q["amountIn"] != "1000" || len(offer["warnings"].([]any)) == 0 {
		t.Fatalf("unexpected quote %v", quoted)
	}
	args := map[string]any{"chainId": 1030, "from": swapOwner, "quote": q, "slippageBps": 0}
	needs := callMCPTool(t, ctx, session, "prepare_swap", args)
	if needs["status"] != "approval_required" || needs["currentAllowance"] != "42" || needs["requiredAllowance"] != "1000" || needs["walletRequest"] != nil {
		t.Fatalf("unexpected approval requirement %v", needs)
	}
	approval := callMCPTool(t, ctx, session, "prepare_erc20_approval", needs["approvalArgs"])
	if approval["owner"] != swapOwner || approval["spender"] != r.d.Router.Hex() || approval["targetAllowance"] != "1000" || approval["walletRequest"] == nil {
		t.Fatalf("unexpected approval %v", approval)
	}
	if retry := callMCPTool(t, ctx, session, "prepare_swap", args); retry["status"] != "approval_required" || retry["walletRequest"] != nil {
		t.Fatalf("accepted unexecuted approval %v", retry)
	}
	r.approved.Store(true)
	changed := callMCPTool(t, ctx, session, "prepare_swap", args)
	if changed["status"] != "quote_updated" || changed["quote"].(map[string]any)["quotedAmount"] != "999" || changed["walletRequest"] != nil {
		t.Fatalf("unexpected quote update %v", changed)
	}
	args["quote"] = changed["quote"]
	ready := callMCPTool(t, ctx, session, "prepare_swap", args)
	if ready["status"] != "ready" || ready["currentAllowance"] != "1000" || ready["slippageBps"] != json.Number("0") || ready["amountOutMin"] != "999" {
		t.Fatalf("unexpected preview %v", ready)
	}
	wallet := ready["walletRequest"].(map[string]any)
	tx := wallet["params"].([]any)[0].(map[string]any)
	if wallet["method"] != "eth_sendTransaction" || tx["from"] != swapOwner || tx["to"] != r.d.Router.Hex() || !strings.HasPrefix(tx["data"].(string), "0x18cbafe5") {
		t.Fatalf("unexpected wallet request %v", wallet)
	}
}

func TestSwapExactOutputAndErrors(t *testing.T) {
	session, ctx, cleanup := swapMCPClient(t)
	defer cleanup()
	args := map[string]any{"chainId": 1030, "tokenIn": "CFX", "tokenOut": swapUSDT, "amountOut": "100"}
	quoted := callMCPTool(t, ctx, session, "quote_swap", args)
	ready := callMCPTool(t, ctx, session, "prepare_swap", map[string]any{"chainId": 1030, "from": swapOwner, "quote": singleOffer(t, quoted)["quote"], "slippageBps": 5000})
	if ready["status"] != "ready" || ready["amountIn"] != "223" || ready["amountInMax"] != "334" || ready["walletRequest"] == nil {
		t.Fatalf("unexpected exact output preview %v", ready)
	}
	args["amountOut"] = "1000"
	checkMCPError(t, ctx, session, "quote_swap", args, "liquidity")
	args["tokenOut"] = swapOwner
	checkMCPError(t, ctx, session, "quote_swap", args, "route")
	for fault, hint := range map[string]string{"balance": "short by 1", "allowance": "allowance", "quote": "cannot read"} {
		t.Run(fault, func(t *testing.T) {
			r := newMCPSwapRPC(t)
			r.fault = fault
			session, ctx, cleanup := r.connect(t)
			defer cleanup()
			if fault == "quote" {
				checkMCPError(t, ctx, session, "quote_swap", swapQuoteArgs(), hint)
				return
			}
			got := callMCPTool(t, ctx, session, "quote_swap", swapQuoteArgs())
			checkMCPError(t, ctx, session, "prepare_swap", map[string]any{"chainId": 1030, "quote": singleOffer(t, got)["quote"], "slippageBps": 0, "from": swapOwner}, hint)
		})
	}
}

func singleOffer(t *testing.T, result map[string]any) map[string]any {
	t.Helper()
	offers, ok := result["quotes"].([]any)
	if !ok || len(offers) != 1 || result["quote"] != nil {
		t.Fatal(result)
	}
	offer := offers[0].(map[string]any)
	if len(offer["quote"].(map[string]any)) != 6 || len(offer["routes"].([]any)) == 0 || offer["blockHash"] == nil {
		t.Fatal(offer)
	}
	return offer
}
