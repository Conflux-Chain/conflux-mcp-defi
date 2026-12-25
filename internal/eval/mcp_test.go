package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

func discovered(t *testing.T, s Snapshot) Tools {
	t.Helper()
	b, closeB, err := WithMCP(t.Context(), s, Common(s))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeB)
	if _, err := b.List(t.Context()); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMCPDiscovery(t *testing.T) {
	s := snapshot(t, 11)
	a := Common(s)
	b, closeB, err := WithMCP(t.Context(), s, Common(s))
	if err != nil {
		t.Fatal(err)
	}
	defer closeB()
	local := b.(*mcpTools)
	if local.session != nil {
		t.Fatal("discovery ran before timing started")
	}
	ctx := t.Context()
	plain, err := a.List(ctx)
	if err != nil || len(plain) != 6 {
		t.Fatal(err)
	}
	list, err := b.List(ctx)
	if err != nil || local.session == nil || len(list) <= len(plain) || !reflect.DeepEqual(plain, list[:len(plain)]) {
		t.Fatalf("common tools differ or discovery failed: %v", err)
	}
	seen := map[string]bool{}
	for _, raw := range list[len(plain):] {
		var tool struct {
			Type     string
			Function struct {
				Name, Description string
				Parameters        struct{ Properties map[string]json.RawMessage }
			}
		}
		if json.Unmarshal(raw, &tool) != nil || tool.Type != "function" || tool.Function.Description == "" ||
			tool.Function.Parameters.Properties["chainId"] == nil || seen[tool.Function.Name] {
			t.Fatalf("bad function: %s", raw)
		}
		seen[tool.Function.Name] = true
	}
	for _, name := range []string{"list_whitelisted_tokens", "get_asset_overview", "list_pos_pools", "get_pos_pool_positions",
		"prepare_pos_pool_transaction", "prepare_cfx_transfer", "prepare_erc20_transfer", "get_erc20_allowance", "prepare_erc20_approval",
		"get_transaction_status", "quote_swap", "prepare_swap"} {
		if !seen[name] {
			t.Error("not discovered", name)
		}
	}
	session := local.session
	list[len(plain)][0] = '!'
	again, err := b.List(ctx)
	if err != nil || local.session != session || !json.Valid(again[len(plain)]) {
		t.Fatal("discovery cache", err)
	}
	const name = "list_whitelisted_tokens"
	const args = `{"chainId":71}`
	if e, err := a.Invoke(ctx, Call{Name: name, Args: json.RawMessage(args)}); !errors.Is(err, ErrUnsupported) || !e.Failed {
		t.Fatal("A invoked MCP")
	}
	e := invoke(t, b, name, args)
	if e.RPCs != 0 || len(e.Reads) != 0 || e.Subcalls != 0 || bytes.Count(e.Result, []byte(`"symbol":"USDC"`)) != 2 || bytes.Contains(e.Result, []byte("structuredContent")) {
		t.Fatalf("warm-up leaked or duplicate content: %s", e.Result)
	}
	const lookup = `{"chainId":71,"topic":"tokens","query":"USDC"}`
	if !bytes.Equal(invoke(t, a, "lookup_reference", lookup).Result, invoke(t, b, "lookup_reference", lookup).Result) {
		t.Fatal("B lost the shared tools")
	}
	for _, bad := range []string{`{"chainId":1030}`, `{"chainId":"71"}`, `{"chainId":71.0}`, `{"chainId":71,"unsafe":"private-marker"}`, `{`} {
		e, err := b.Invoke(ctx, Call{Name: name, Args: json.RawMessage(bad)})
		raw, _ := json.Marshal(e)
		if err == nil || !e.Failed || e.Call.Args != nil || e.RPCs != 0 || bytes.Contains(raw, []byte("private-marker")) || strings.Contains(err.Error(), "private-marker") {
			t.Fatalf("invalid request: %s, %v", raw, err)
		}
	}
}

func TestMCPBalanceIsolation(t *testing.T) {
	const args = `{"chainId":1030,"from":"` + account + `","to":"` + recipient + `","token":"` + usdt0 + `","amount":"100000000"}`
	const read = `{"chainId":1030,"source":"espace","method":"eth_call","params":[{"from":"` + account + `","to":"` + usdt0 + `","data":"` + balanceData + `"},"latest"]}`
	s := snapshot(t, 3)
	b, short := discovered(t, s), discovered(t, snapshot(t, 9))
	direct := invoke(t, Common(s), "read_data", read)
	for range 2 {
		transfer := invoke(t, b, "prepare_erc20_transfer", args)
		if !slices.Contains(transfer.Reads, direct.Reads[0]) || !bytes.Contains(transfer.Result, []byte(`"tokenBalance":"150000000"`)) ||
			!bytes.Contains(transfer.Result, []byte(`"walletRequest"`)) || transfer.RPCs != len(transfer.Reads) {
			t.Fatal(string(transfer.Result), transfer.Reads)
		}
		e, err := short.Invoke(t.Context(), Call{Name: "prepare_erc20_transfer", Args: json.RawMessage(args)})
		var result map[string]string
		if err == nil || !e.Failed || json.Unmarshal(e.Result, &result) != nil || len(result) != 1 || !strings.Contains(result["error"], "short by 1 minimum units") ||
			len(e.Reads) != 2 || e.RPCs != 2 || e.Reads[1].Block == direct.Reads[0].Block {
			t.Fatal(string(e.Result), e.Reads, err)
		}
	}
}

func TestMCPSources(t *testing.T) {
	const ownerAndSpender = `"owner":"` + account + `","token":"` + usdt + `","spender":"0xe37b52296b0baa91412cd0cd97975b0805037b84"`
	for _, tc := range []struct {
		id                               int
		tool, args, want, source, method string
	}{
		{1, "get_asset_overview", `{"chainId":1030,"address":"` + account + `"}`, `"totalQuote":"165.75"`, "scan", "/account/tokens"},
		{2, "list_whitelisted_tokens", `{"chainId":1030}`, `"symbol":"USDT0"`, "", ""},
		{4, "prepare_cfx_transfer", `{"chainId":1030,"from":"` + account + `","to":"` + recipient + `","amount":"all"}`, `"amount":"9999496000000000000"`, "espace", "eth_estimateGas"},
		{5, "get_erc20_allowance", `{"chainId":1030,` + ownerAndSpender + `}`, `"allowance":"125000000000000000000"`, "espace", "eth_call"},
		{5, "prepare_erc20_approval", `{"chainId":1030,` + ownerAndSpender + `,"amount":"0"}`, `"targetAllowance":"0"`, "espace", "eth_estimateGas"},
		{7, "list_pos_pools", `{"chainId":1030}`, `"serviceFeePercent":"10"`, "core", "cfx_call"},
		{8, "get_transaction_status", `{"chainId":1030,"txHash":"0x64dc523d01f69f1f6ee04397b3ff6f37465e6bb20ffbd5d31c46ed3d5903f9ba"}`, `"networkFee":"4218620000000000"`, "espace", "trace_transaction"},
		{10, "prepare_erc20_transfer", `{"chainId":1030,"from":"` + account + `","to":"` + recipient + `","token":"0x4444444444444444444444444444444444444444","amount":"250000000"}`, `"isWhitelisted":false`, "espace", "eth_estimateGas"},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			s, err := NewSnapshot(mustCases(t)[tc.id-1], time.Now())
			if err != nil {
				t.Fatal(err)
			}
			e := invoke(t, discovered(t, s), tc.tool, tc.args)
			if !bytes.Contains(e.Result, []byte(tc.want)) {
				t.Fatal(string(e.Result))
			}
			if tc.source == "" {
				if len(e.Reads) != 0 || e.RPCs != 0 {
					t.Fatal("unexpected reads for static data")
				}
			} else if !slices.ContainsFunc(e.Reads, func(k Key) bool { return k.Source == tc.source && k.Method == tc.method }) {
				t.Fatal(string(e.Result), e.Reads)
			}
			if tc.id == 7 && (e.RPCs != 6 || e.Subcalls != 26) {
				t.Fatalf("pool reads: %d RPCs, %d subcalls", e.RPCs, e.Subcalls)
			}
		})
	}
}

func TestMCPQuotes(t *testing.T) {
	s := snapshot(t, 6)
	a, b := Common(s), discovered(t, s)
	const w = "0x14b2d3bc65e74dae1030eafd8ac30c533c976a9b"
	direct := invoke(t, a, "read_contracts", `{"chainId":1030,"source":"espace","calls":[
        {"to":"0xe37b52296b0baa91412cd0cd97975b0805037b84","method":"getAmountsOut","args":["30000000000000000000",["`+usdt+`","`+w+`"]]},
        {"to":"0x8e52aa02245134becdf3e0405a40ae04e151ed5c","method":"quoteExactInput","args":["`+usdt+`000bb8`+w[2:]+`","30000000000000000000"]}
    ]}`)
	const args = `{"chainId":1030,"tokenIn":"` + usdt + `","tokenOut":"CFX","dex":"all","amountIn":"30000000000000000000"}`
	var last Evidence
	for range 2 {
		e := invoke(t, b, "quote_swap", args)
		var q service.SwapQuotes
		if json.Unmarshal(e.Result, &q) != nil || len(q.Quotes) != 2 || len(q.Failures) != 0 || e.RPCs == 0 || e.Subcalls == 0 ||
			!slices.ContainsFunc(e.Reads, func(k Key) bool { return k.Source == "wallfreex" }) {
			t.Fatal(string(e.Result), e.Reads)
		}
		for _, k := range direct.Reads {
			if !slices.Contains(e.Reads, k) {
				t.Fatalf("missing DEX evidence: %+v", k)
			}
		}
		if last.ID != "" && (e.ID == last.ID || !bytes.Equal(e.Result, last.Result) || e.RPCs != last.RPCs || e.Subcalls != last.Subcalls) {
			t.Fatal("recheck changed the quote or counted previous reads")
		}
		last = e
		for _, o := range q.Quotes {
			if o.BlockHash != s.hash.Hex() || !bytes.Contains(direct.Result, []byte(o.Quote.QuotedAmount)) {
				t.Fatal(o)
			}
			if o.Quote.DEX != "wallfreex" {
				continue
			}
			quote, _ := json.Marshal(o.Quote)
			p := invoke(t, b, "prepare_swap", `{"chainId":1030,"from":"`+account+`","slippageBps":50,"quote":`+string(quote)+`}`)
			var prep service.SwapPreparation
			if json.Unmarshal(p.Result, &prep) != nil || prep.Status != "approval_required" || prep.WalletRequest != nil ||
				prep.CurrentAllowance != "5000000000000000000" || prep.RequiredAllowance != "30000000000000000000" ||
				prep.ApprovalArgs == nil || !strings.EqualFold(prep.ApprovalArgs.Spender, "0x3b02e356d09e758e2711bc64cf33e48f3e1239b8") ||
				slices.Contains(p.Reads, direct.Reads[0]) || !slices.Contains(p.Reads, direct.Reads[1]) {
				t.Fatal(string(p.Result), p.Reads)
			}
		}
	}
}

func TestMCPChangedQuote(t *testing.T) {
	s := snapshot(t, 12)
	b := discovered(t, s)
	direct := invoke(t, Common(s), "read_contracts", `{"chainId":1030,"source":"espace","calls":[{
		"to":"0xe37b52296b0baa91412cd0cd97975b0805037b84","method":"getAmountsOut",
		"args":["300000000000000000000",["0x14b2d3bc65e74dae1030eafd8ac30c533c976a9b","`+usdt+`"]]
	}]}`)
	var input publicContext
	if err := json.Unmarshal(mustCases(t)[11].Input, &input); err != nil {
		t.Fatal(err)
	}
	quote, _ := json.Marshal(input.Quote)
	args := `{"chainId":1030,"from":"` + account + `","slippageBps":50,"quote":` + string(quote) + `}`
	first := invoke(t, b, "prepare_swap", args)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			e, err := b.Invoke(t.Context(), Call{Name: "prepare_swap", Args: json.RawMessage(args)})
			var p service.SwapPreparation
			if err != nil || json.Unmarshal(e.Result, &p) != nil || p.Status != "quote_updated" || p.WalletRequest != nil ||
				p.Quote.QuotedAmount != "9974005092991974050" || !bytes.Contains(direct.Result, []byte(p.Quote.QuotedAmount)) ||
				!slices.Contains(e.Reads, direct.Reads[0]) || !bytes.Equal(e.Result, first.Result) ||
				e.RPCs != first.RPCs || e.Subcalls != first.Subcalls || len(e.Reads) != len(first.Reads) {
				t.Error(string(e.Result), err)
			}
		})
	}
	wg.Wait()
}

func TestMCPMissing(t *testing.T) {
	s := snapshot(t, 6)
	var k Key
	for key := range s.records {
		if key.Source == "wallfreex" {
			k = key
			delete(s.records, k)
		}
	}
	b := discovered(t, s)
	e, err := b.Invoke(t.Context(), Call{Name: "quote_swap", Args: json.RawMessage(`{"chainId":1030,"tokenIn":"` + usdt + `","tokenOut":"CFX","dex":"all","amountIn":"30000000000000000000"}`)})
	if !errors.Is(err, ErrMissing) || !e.Failed || e.Missing == nil || *e.Missing != k || e.Call.Args == nil {
		t.Fatal(string(e.Result), err)
	}
	clean := invoke(t, b, "list_whitelisted_tokens", `{"chainId":1030}`)
	if clean.Missing != nil || clean.RPCs != 0 || len(clean.Reads) != 0 {
		t.Fatal("previous call leaked")
	}
	s = snapshot(t, 3)
	delete(s.records, s.key("espace", "eth_chainId"))
	if _, closeB, err := WithMCP(t.Context(), s, Common(s)); !errors.Is(err, ErrMissing) {
		if closeB != nil {
			closeB()
		}
		t.Fatal("missing warm-up data", err)
	}
}

func TestMCPResult(t *testing.T) {
	schema, err := jsonschema.For[struct {
		Status string `json:"status"`
	}](nil)
	if err != nil {
		t.Fatal(err)
	}
	output, err := schema.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		text string
		data any
	}{
		{`{"status":"ready"}`, map[string]any{"status": "quote_updated"}},
		{`{"unknown":true}`, map[string]any{"unknown": true}},
		{`{"status":"ready"}`, nil},
		{"invalid JSON", map[string]any{"status": "ready"}},
	} {
		r := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: tc.text}}, StructuredContent: tc.data}
		if _, err := toolResult(r, output); err == nil {
			t.Fatalf("accepted invalid result %s", tc.text)
		}
	}
}

func TestMCPErrorRedaction(t *testing.T) {
	for _, msg := range []string{"GET https://rpc.invalid/private-marker", "Authorization: Bearer private-marker", "panic: private-marker\nstack trace"} {
		r := &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: msg}}}
		if data, err := toolResult(r, nil); data != nil || err == nil || strings.Contains(err.Error(), "private-marker") {
			t.Error("sensitive error relayed")
		}
	}
}

func TestMCPCancellation(t *testing.T) {
	s := snapshot(t, 3)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b, closeB, err := WithMCP(ctx, s, Common(s))
	if err != nil {
		t.Fatal(err)
	}
	defer closeB()
	if _, err := b.List(ctx); err != nil {
		t.Fatal(err)
	}
	local := b.(*mcpTools)
	cancel()
	select {
	case <-local.done:
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not close MCP")
	}
	if conn, err := net.DialTimeout("tcp", local.addr, time.Second); err == nil {
		conn.Close()
		t.Fatal("listener still alive")
	}
	if _, err := b.List(t.Context()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if e, err := b.Invoke(t.Context(), Call{Name: "list_whitelisted_tokens", Args: json.RawMessage(`{"chainId":1030}`)}); !errors.Is(err, context.Canceled) || !e.Failed || e.RPCs != 0 {
		t.Fatal(e, err)
	}
	if _, closeOther, err := WithMCP(ctx, s, Common(s)); !errors.Is(err, context.Canceled) {
		if closeOther != nil {
			closeOther()
		}
		t.Fatal("started with canceled context", err)
	}
}
