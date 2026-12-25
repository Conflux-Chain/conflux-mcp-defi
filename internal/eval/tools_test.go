package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

func invoke(t *testing.T, tools Tools, name, args string) Evidence {
	t.Helper()
	c := Call{ID: "call-1", Name: name, Args: json.RawMessage(args)}
	e, err := tools.Invoke(t.Context(), c)
	if err != nil || e.Failed || e.ID == "" || e.Call.ID != c.ID || e.Call.Name != name || !bytes.Equal(e.Call.Args, c.Args) || !json.Valid(e.Result) || e.Elapsed < 0 {
		t.Fatalf("%s returned %+v: %s, %v", name, e.Call, string(e.Result), err)
	}
	return e
}

func TestToolsCommon(t *testing.T) {
	a, b := Common(snapshot(t, 11)), Common(snapshot(t, 11))
	first, err := a.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	second, err := b.List(t.Context())
	if err != nil || len(first) != 6 || !reflect.DeepEqual(first, second) {
		t.Fatalf("unequal tool lists: %v", err)
	}
	names := map[string]bool{}
	for _, raw := range first {
		var d struct {
			Type     string
			Function struct {
				Name, Description string
				Parameters        struct {
					Type       string
					Properties map[string]json.RawMessage
				}
			}
		}
		if json.Unmarshal(raw, &d) != nil || d.Type != "function" || d.Function.Description == "" || d.Function.Parameters.Type != "object" || len(d.Function.Parameters.Properties) == 0 || names[d.Function.Name] {
			t.Fatalf("invalid schema %s", raw)
		}
		names[d.Function.Name] = true
	}
	for _, name := range []string{"lookup_reference", "read_data", "read_contracts", "encode_abi", "decode_abi", "calculate"} {
		if !names[name] {
			t.Fatal(name)
		}
	}
	first[0][0] = '!'
	again, _ := a.List(t.Context())
	if !reflect.DeepEqual(second, again) {
		t.Fatal("shared definitions")
	}
	args := `{"chainId":71,"topic":"tokens","query":"USDC"}`
	x, y := invoke(t, a, "lookup_reference", args), invoke(t, b, "lookup_reference", args)
	if !bytes.Equal(x.Result, y.Result) || x.ID == y.ID {
		t.Fatal("groups must have equal results with distinct evidence IDs")
	}
	for _, addr := range []string{"0x349298b0e20df67defd6efb8f3170cf4a32722ef", "0xfbef97434ffd0587e5a1c88efd5f7bdc405ba6fa"} {
		if !strings.Contains(string(x.Result), addr) {
			t.Fatalf("missing namesake %s", addr)
		}
	}
	if bytes.Contains(x.Result, []byte("0x6963efed")) {
		t.Fatal("cross-chain token")
	}
}

func TestToolsSchemaArrays(t *testing.T) {
	list, err := Common(snapshot(t, 3)).List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range list {
		var d struct {
			Function struct{ Parameters jsonschema.Schema }
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		props := d.Function.Parameters.Properties
		for _, p := range []*jsonschema.Schema{props["params"], props["args"], props["calls"]} {
			if p == nil {
				continue
			}
			if p.Type != "array" || p.Items == nil {
				t.Errorf("use an explicit array for %s", p.Description)
			}
			if args := p.Items.Properties["args"]; args != nil && args.Type != "array" {
				t.Error("contract args must be an array")
			}
		}
	}
}

func TestToolsReferences(t *testing.T) {
	tools := Common(snapshot(t, 3))
	for topic, fragment := range map[string]string{"swappi": "0xe37b52296b0baa91412cd0cd97975b0805037b84", "wallfreex": "0x3b02e356d09e758e2711bc64cf33e48f3e1239b8", "transfer": "120", "pos": "userSummary", "rpc": "eth_call", "history": "gasFee", "swap": "allowance", "abi": "transfer"} {
		e := invoke(t, tools, "lookup_reference", `{"chainId":1030,"topic":"`+topic+`"}`)
		if !strings.Contains(string(e.Result), fragment) {
			t.Errorf("%s: %s", topic, e.Result)
		}
	}
	a := invoke(t, tools, "lookup_reference", `{"chainId":1030,"topic":"tokens","query":"USDT0"}`)
	if !strings.Contains(string(a.Result), usdt0) || strings.Contains(string(a.Result), usdt) {
		t.Fatal(string(a.Result))
	}
}

func TestToolsWhitelist(t *testing.T) {
	if docs.Version != mustCases(t)[0].Version {
		t.Fatal("reference version is not pinned to the cases")
	}
	for _, chain := range []int{1030, 71} {
		want, err := service.ListWhitelistedTokens(chain)
		got := docs.Networks[chain].Tokens
		if err != nil || len(want) != len(got) {
			t.Fatalf("chain %d tokens: %d, want %d", chain, len(got), len(want))
		}
		for i, v := range want {
			if got[i].Address != v.Address || got[i].Decimals != v.Decimals || got[i].Name != v.Name || got[i].Symbol != v.Symbol {
				t.Errorf("chain %d reference mismatch for %s", chain, v.Address)
			}
		}
	}
}

func TestToolsSwapAndStakingReads(t *testing.T) {
	const w = "0x14b2d3bc65e74dae1030eafd8ac30c533c976a9b"
	path := usdt + "000bb8" + w[2:]
	tools := Common(snapshot(t, 6))
	e := invoke(t, tools, "read_contracts", `{"chainId":1030,"source":"espace","calls":[
		{"to":"0xe37b52296b0baa91412cd0cd97975b0805037b84","method":"getAmountsOut","args":["30000000000000000000",["`+usdt+`","`+w+`"]]},
		{"to":"0x8e52aa02245134becdf3e0405a40ae04e151ed5c","method":"quoteExactInput","args":["`+path+`","30000000000000000000"]}
	]}`)
	if e.RPCs != 1 || e.Subcalls != 2 || len(e.Reads) != 2 || e.Reads[0].Block != e.Reads[1].Block ||
		!strings.Contains(string(e.Result), "897481428682466771818") || !strings.Contains(string(e.Result), "899000000000000000000") {
		t.Fatal(string(e.Result))
	}
	quote := invoke(t, tools, "read_data", `{"chainId":1030,"source":"wallfreex","method":"quote","params":[{"tokenInChainId":"1030","tokenOutChainId":"1030","tokenInAddress":"`+usdt+`","tokenOutAddress":"`+w+`","amount":"30000000000000000000","type":"exactIn"}]}`)
	if quote.RPCs != 0 || len(quote.Reads) != 1 || quote.Reads[0].Source != "wallfreex" {
		t.Fatal(quote)
	}
	overview := invoke(t, tools, "read_data", `{"chainId":1030,"source":"scan","method":"/account/tokens","params":[{"account":"`+account+`","skip":"0","limit":"100"}]}`)
	if overview.RPCs != 0 || !strings.Contains(string(overview.Result), "100000000000000000001") {
		t.Fatal(string(overview.Result))
	}
	stake := invoke(t, Common(snapshot(t, 1)), "read_contracts", `{"chainId":1030,"source":"espace","calls":[
		{"to":"0x3cbc6f7d406fe9701573fe6ddf28f4f17b5d46a3","method":"increaseStake","args":["1"],"value":"1000000000000000000"},
		{"to":"0x3cbc6f7d406fe9701573fe6ddf28f4f17b5d46a3","method":"increaseStake","args":["1"],"value":"1000000000000000000000"}
	]}`)
	var got struct{ Results []contractResult }
	if json.Unmarshal(stake.Result, &got) != nil || len(got.Results) != 2 || got.Results[0].Success || got.Results[0].Revert == "" || !got.Results[1].Success {
		t.Fatal(string(stake.Result))
	}
}

func TestToolsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	tools := Common(snapshot(t, 3))
	if _, err := tools.List(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	e, err := tools.Invoke(ctx, Call{ID: "cancel", Name: "read_data", Args: json.RawMessage(`{"chainId":1030,"source":"espace","method":"eth_chainId","params":[]}`)})
	if !errors.Is(err, context.Canceled) || !e.Failed || e.RPCs != 0 || len(e.Reads) != 0 {
		t.Fatal(e, err)
	}
}

func TestToolsABI(t *testing.T) {
	tools := Common(snapshot(t, 3))
	enc := invoke(t, tools, "encode_abi", `{"method":"transfer","args":["`+recipient+`","100000000"]}`)
	data := "0xa9059cbb" + strings.Repeat("0", 24) + recipient[2:] + strings.Repeat("0", 57) + "5f5e100"
	if !strings.Contains(string(enc.Result), data) {
		t.Fatal(string(enc.Result))
	}
	dec := invoke(t, tools, "decode_abi", `{"method":"transfer","mode":"input","data":"`+data+`"}`)
	if !strings.Contains(string(dec.Result), recipient) || !strings.Contains(string(dec.Result), `"100000000"`) {
		t.Fatal(string(dec.Result))
	}
	max := invoke(t, tools, "decode_abi", `{"method":"balanceOf","mode":"output","data":"0x`+strings.Repeat("f", 64)+`"}`)
	if !strings.Contains(string(max.Result), "115792089237316195423570985008687907853269984665640564039457584007913129639935") {
		t.Fatal(string(max.Result))
	}
}

func TestToolsReadEvidence(t *testing.T) {
	tools := Common(snapshot(t, 3))
	a := invoke(t, tools, "read_data", `{"chainId":1030,"source":"espace","method":"eth_call","params":[{"to":"`+usdt0+`","data":"`+balanceData+`"},"latest"]}`)
	if len(a.Reads) != 1 || a.Reads[0].Block == "" || a.Reads[0].Method != "eth_call" || a.RPCs != 1 || a.Subcalls != 0 {
		t.Fatal(a)
	}
	b := invoke(t, tools, "read_contracts", `{"chainId":1030,"source":"espace","calls":[{"to":"`+usdt0+`","method":"balanceOf","args":["`+account+`"]},{"to":"`+usdt0+`","method":"decimals","args":[]}]}`)
	if b.RPCs != 1 || b.Subcalls != 2 || len(b.Reads) != 2 || b.Reads[0] != a.Reads[0] || !strings.Contains(string(b.Result), `"150000000"`) {
		t.Fatal(string(b.Result), b.Reads)
	}
	c := invoke(t, tools, "calculate", `{"expression":"n * 30 / 100","variables":{"n":"1000000000000000001"}}`)
	if !strings.Contains(string(c.Result), `"300000000000000000"`) || len(c.Reads) != 0 || c.RPCs != 0 {
		t.Fatal(c)
	}
	core := invoke(t, Common(snapshot(t, 7)), "read_contracts", `{"chainId":1030,"source":"core","calls":[{"to":"0x84c9fe134d33f61ae7a823ddf623223fb95d2113","method":"_userShareRatio","args":["0x8dc66bb7363c4cbda31d82e5c9a8e92970933c26"]}]}`)
	if core.RPCs != 1 || core.Subcalls != 1 || core.Reads[0].Block != "0x123" || !strings.Contains(string(core.Result), `"9000"`) {
		t.Fatal(string(core.Result))
	}
}

func TestToolsRejected(t *testing.T) {
	tools := Common(snapshot(t, 3))
	t.Setenv("EVAL_LOCAL_TEST", "must-not-be-visible")
	for _, tc := range []struct{ name, args string }{
		{"read_file", `{"file":"cases/expected.json"}`}, {"lookup_reference", `{"chainId":1030,"topic":"../cases/expected.json"}`},
		{"lookup_reference", `{"chainId":1030,"topic":"tokens","query":"https://example.org"}`},
		{"lookup_reference", `{"chainId":71,"topic":"tokens"}`}, {"lookup_reference", `{"chainId":"1030","topic":"tokens"}`},
		{"lookup_reference", `{"chainId":1030,"topic":"tokens","session":"other"}`},
		{"read_data", `{"chainId":1030,"source":"https://example.org","method":"eth_chainId","params":[]}`},
		{"read_data", `{"chainId":1030,"source":"espace","method":"eth_sendTransaction","params":[]}`},
		{"read_data", `{"chainId":1030,"source":"espace","method":"eth_chainId","params":[],"url":"https://example.org"}`},
		{"read_contracts", `{"chainId":1030,"source":"espace","calls":[]}`},
		{"read_contracts", `{"chainId":1030,"source":"espace","calls":[{"to":"` + usdt0 + `","method":"transfer","args":["` + recipient + `","100000000"]}]}`},
		{"calculate", `{"expression":"os.Getenv(\"EVAL_LOCAL_TEST\")"}`}, {"calculate", `{"expression":"1/0"}`},
		{"encode_abi", `{"method":"transfer","args":["` + recipient + `",100000000]}`},
		{"encode_abi", `{"method":"approve","args":["` + recipient + `","-1"]}`},
		{"decode_abi", `{"method":"balanceOf","mode":"input","data":"0xffffffff"}`},
		{"decode_abi", `{"method":"balanceOf","mode":"output","data":"0x` + strings.Repeat("0", 66) + `"}`},
		{"calculate", `{"expression":"1"}{}`}, {"calculate", `null`},
	} {
		e, err := tools.Invoke(t.Context(), Call{ID: "bad", Name: tc.name, Args: json.RawMessage(tc.args)})
		if err == nil || !e.Failed || e.ID == "" || !json.Valid(e.Result) || strings.Contains(string(e.Result), "must-not-be-visible") {
			t.Errorf("unexpected result %s %s %s", tc.name, tc.args, e.Result)
		}
	}
}

func TestToolsMissingAndIsolation(t *testing.T) {
	s := snapshot(t, 3)
	tools := Common(s)
	c := Call{ID: "test", Name: "read_data", Args: json.RawMessage(`{"chainId":1030,"source":"espace","method":"eth_getBalance","params":["` + account + `","latest"]}`)}
	e, err := tools.Invoke(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	delete(s.records, e.Reads[0])
	missing, err := tools.Invoke(t.Context(), c)
	if !errors.Is(err, ErrMissing) || missing.Missing == nil || *missing.Missing != e.Reads[0] || !missing.Failed || !bytes.Equal(missing.Call.Args, c.Args) {
		t.Fatal(err, missing)
	}
	c.Args[0] = '!'
	if !json.Valid(e.Call.Args) {
		t.Fatal("shared request bytes")
	}
	const n = 16
	ids := make(chan string, n)
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			e, err := tools.Invoke(t.Context(), Call{ID: "repeat", Name: "read_data", Args: json.RawMessage(`{"chainId":1030,"source":"espace","method":"eth_chainId","params":[]}`)})
			if err != nil || len(e.Reads) != 1 || e.Reads[0].Method != "eth_chainId" || e.RPCs != 1 {
				t.Errorf("cross-call contamination %v", err)
			}
			ids <- e.ID
		})
	}
	wg.Wait()
	close(ids)
	seen := map[string]bool{}
	for id := range ids {
		if id == "" || seen[id] {
			t.Fatal("invalid evidence id")
		}
		seen[id] = true
	}
}
