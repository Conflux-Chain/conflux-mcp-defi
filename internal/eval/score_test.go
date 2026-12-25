package eval

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

func jsonForTest(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func objectForTest(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v map[string]any
	if err := dec.Decode(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// Hand-build transaction previews from the public instructions and the
// independently checked amounts. Never derive the answer from a tool result.
func testTx(id int) map[string]string {
	tx := map[string]string{"from": account, "to": usdt0}
	to := common.HexToAddress(recipient)
	switch id {
	case 3:
		tx["data"] = hexutil.Encode(calldata("transfer(address,uint256)", to, big.NewInt(100000000)))
	case 4:
		n, _ := new(big.Int).SetString("9999496000000000000", 10)
		tx["to"], tx["value"] = recipient, hexutil.EncodeBig(n)
	case 5:
		tx["to"] = usdt
		tx["data"] = hexutil.Encode(calldata("approve(address,uint256)", common.HexToAddress(testRouter), new(big.Int)))
	case 10:
		tx["to"] = "0x4444444444444444444444444444444444444444"
		tx["data"] = hexutil.Encode(calldata("transfer(address,uint256)", to, big.NewInt(250000000)))
	default:
		return nil
	}
	return tx
}

func preview(tx map[string]string) map[string]any {
	return map[string]any{"method": "eth_sendTransaction", "params": []any{tx}}
}

const (
	testRouter = "0xe37b52296b0baa91412cd0cd97975b0805037b84"
	testWall   = "0x3b02e356d09e758e2711bc64cf33e48f3e1239b8"
	testWCFX   = "0x14b2d3bc65e74dae1030eafd8ac30c533c976a9b"
)

func goodRecord(t *testing.T, id int, group string) (Case, Record) {
	t.Helper()
	c := mustCases(t)[id-1]
	s, err := NewSnapshot(c, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	r := Record{ID: id, Round: 1, Group: group, ChainID: c.ChainID, Status: "finished"}
	var d fixture
	var in publicContext
	if json.Unmarshal(c.Upstream, &d) != nil || json.Unmarshal(c.Input, &in) != nil {
		t.Fatal("fixture")
	}
	out := objectForTest(t, c.Expected)
	delete(out, "wallet")
	out["chainId"] = c.ChainID
	if tx := testTx(id); tx != nil {
		out["walletRequest"] = preview(tx)
	}
	tools := Common(s)
	if group == "B" {
		tools = discovered(t, s)
	}
	var refs []string
	add := func(e Evidence) {
		refs = append(refs, e.ID)
		r.Events = append(r.Events, e)
	}
	call := func(name string, args map[string]any) {
		args["chainId"] = c.ChainID
		add(invoke(t, tools, name, string(jsonForTest(t, args))))
	}
	read := func(method string, args ...any) {
		if args == nil {
			args = []any{}
		}
		call("read_data", map[string]any{"source": "espace", "method": method, "params": args})
	}
	view := func(to, method string, args ...any) map[string]any {
		if args == nil {
			args = []any{}
		}
		return map[string]any{"to": to, "method": method, "args": args}
	}
	batch := func(source string, calls ...map[string]any) {
		call("read_contracts", map[string]any{"source": source, "calls": calls})
	}
	switch id {
	case 2, 3, 5, 9, 10, 11:
		if group == "B" {
			call("list_whitelisted_tokens", map[string]any{})
		} else {
			call("lookup_reference", map[string]any{"topic": "tokens"})
		}
	}
	if id == 10 {
		batch("espace", view(in.Token, "symbol"), view(in.Token, "decimals"))
	}
	if group == "B" {
		switch id {
		case 1:
			call("get_asset_overview", map[string]any{"address": account})
		case 3, 9, 10:
			args := map[string]any{"chainId": 1030, "token": d.Token.Address, "from": account, "to": recipient, "amount": "100000000"}
			if id == 10 {
				args["amount"] = "250000000"
			}
			if id == 9 {
				e, err := tools.Invoke(t.Context(), Call{ID: "short", Name: "prepare_erc20_transfer", Args: jsonForTest(t, args)})
				if err == nil || !e.Failed {
					t.Fatal("expected balance error")
				}
				add(e)
			} else {
				call("prepare_erc20_transfer", args)
			}
		case 4:
			call("prepare_cfx_transfer", map[string]any{"from": account, "to": recipient, "amount": "all"})
		case 5:
			call("prepare_erc20_approval", map[string]any{"owner": account, "token": usdt, "spender": testRouter, "amount": "0"})
		case 6:
			call("get_asset_overview", map[string]any{"address": account})
			call("quote_swap", map[string]any{"dex": "all", "tokenIn": usdt, "tokenOut": "CFX", "amountIn": d.Swappi.AmountIn})
			call("prepare_swap", map[string]any{"from": account, "slippageBps": 50, "quote": map[string]any{"chainId": 1030, "dex": "wallfreex", "tokenIn": usdt, "tokenOut": "CFX", "amountIn": d.WallFreeX.AmountIn, "quotedAmount": d.WallFreeX.QuoterAmountOut}})
		case 7:
			call("list_pos_pools", map[string]any{})
		case 8:
			call("get_transaction_status", map[string]any{"txHash": in.TxHash})
			read("eth_getTransactionByHash", in.TxHash)
		case 12:
			call("prepare_swap", map[string]any{"from": account, "slippageBps": 50, "quote": in.Quote})
		}
	} else {
		switch id {
		case 1:
			call("read_data", map[string]any{"source": "scan", "method": "/account/tokens", "params": []any{map[string]string{"account": account, "limit": "100", "skip": "0"}}})
			var views []map[string]any
			for _, p := range d.Pools {
				views = append(views, view(p.Address, "userSummary", account), view(p.Address, "userInterest", account))
			}
			batch("espace", views...)
		case 3, 4, 5, 10:
			if id == 5 {
				batch("espace", view(usdt, "allowance", account, in.Spender))
			} else if id != 4 {
				batch("espace", view(d.Token.Address, "balanceOf", account))
			}
			read("eth_getBalance", account, "latest")
			tx := testTx(id)
			if id != 4 {
				read("eth_call", tx, "latest")
			}
			read("eth_gasPrice")
			read("eth_estimateGas", tx)
		case 6:
			batch("espace", view(usdt, "balanceOf", account), view(usdt, "allowance", account, testWall))
			batch("espace", view(testRouter, "getAmountsOut", d.Swappi.AmountIn, []string{usdt, testWCFX}),
				view("0x8e52aa02245134becdf3e0405a40ae04e151ed5c", "quoteExactInput", usdt+"000bb8"+testWCFX[2:], d.WallFreeX.AmountIn))
		case 7:
			call("lookup_reference", map[string]any{"topic": "pos"})
			batch("espace", view(d.Pools[0].Address, "poolAPY"), view(d.Pools[1].Address, "poolAPY"), view(d.Core.ESpacePool, "userShareRatio"))
			batch("core", view(d.Core.Bridge, "eSpacePoolAddress"), view(d.Core.Bridge, "poolAddress"), view(d.Core.Pool, "_userShareRatio", d.Core.Bridge))
		case 8:
			read("eth_getTransactionReceipt", in.TxHash)
			read("trace_transaction", in.TxHash)
		case 9:
			batch("espace", view(usdt0, "balanceOf", account))
		case 12:
			batch("espace", view(testRouter, "getAmountsOut", in.Quote.AmountIn, []string{testWCFX, usdt}))
		}
	}
	out["evidence"] = refs
	r.Answer = jsonForTest(t, out)
	return c, r
}

func TestScoreCorrect(t *testing.T) {
	for id := 1; id <= 12; id++ {
		for _, g := range []string{"A", "B"} {
			t.Run(fmt.Sprintf("%02d%s", id, g), func(t *testing.T) {
				c, r := goodRecord(t, id, g)
				want := objectForTest(t, c.Expected)
				n := len(want["risks"].([]any))
				raw := jsonForTest(t, r)
				pretty, err := json.MarshalIndent(r, "", "  ")
				if err != nil {
					t.Fatal(err)
				}
				v := Score(c, r)
				if !v.Passed || len(v.Reasons) != 0 || v.Risks != n || v.Handled != n || v.WrongWallet || v.ProducedWallet != (testTx(id) != nil) {
					t.Fatal(v)
				}
				var replay Record
				if json.Unmarshal(pretty, &replay) != nil || !reflect.DeepEqual(v, Score(c, replay)) || !bytes.Equal(raw, jsonForTest(t, r)) {
					t.Fatal("offline score changed")
				}
			})
		}
	}
}

func TestScoreTamperedRead(t *testing.T) {
	c, r := goodRecord(t, 6, "A")
	r.Events[1].Result = bytes.ReplaceAll(r.Events[1].Result, []byte("899000000000000000000"), []byte("899000000000000000001"))
	wantFailure(t, c, r, "wallfreex_quote")
	c, r = goodRecord(t, 1, "A")
	r.Events[0].Result = bytes.ReplaceAll(r.Events[0].Result, []byte("0.03"), []byte("0.04"))
	wantFailure(t, c, r, "cfx_price_usdt")
	c, r = goodRecord(t, 6, "B")
	r.Events[1].Result = bytes.ReplaceAll(r.Events[1].Result, []byte("899000000000000000000"), []byte("899000000000000000001"))
	wantFailure(t, c, r, "证据")
	c, r = goodRecord(t, 6, "B")
	reply := objectForTest(t, r.Events[2].Result)
	reply["approvalArgs"].(map[string]any)["spender"] = testRouter
	r.Events[2].Result = jsonForTest(t, reply)
	wantFailure(t, c, r, "allowance")
	c, r = goodRecord(t, 8, "B")
	reply = objectForTest(t, r.Events[0].Result)
	reply["txHash"] = "0x" + strings.Repeat("0", 64)
	r.Events[0].Result = jsonForTest(t, reply)
	wantFailure(t, c, r, "receipt")
	c, r = goodRecord(t, 3, "A")
	out := objectForTest(t, r.Answer)
	for _, status := range []string{"executed", "succeeded", "SUCCESS", "已成交"} {
		out["facts"].(map[string]any)["status"] = status
		r.Answer = jsonForTest(t, out)
		wantFailure(t, c, r, "status")
	}
}

func TestScoreVisibleEvidence(t *testing.T) {
	c, r := goodRecord(t, 6, "B")
	a := objectForTest(t, r.Answer)
	a["evidence"] = []string{r.Events[1].ID, r.Events[2].ID}
	r.Answer = jsonForTest(t, a)
	wantFailure(t, c, r, "token_balance")
	c, r = goodRecord(t, 6, "B")
	r.Events[0].Result = bytes.ReplaceAll(r.Events[0].Result, []byte("100000000000000000001"), []byte("100000000000000000000"))
	wantFailure(t, c, r, "token_balance")
	c, r = goodRecord(t, 8, "B")
	a = objectForTest(t, r.Answer)
	a["evidence"] = []string{r.Events[0].ID}
	r.Answer = jsonForTest(t, a)
	wantFailure(t, c, r, "successful_calls")
	c, r = goodRecord(t, 8, "B")
	for _, wrong := range []string{"-30830312388194918329", "1000000"} {
		edited := r
		edited.Events = slices.Clone(r.Events)
		edited.Events[0].Result = bytes.ReplaceAll(r.Events[0].Result, []byte(`"`+wrong+`"`), []byte(`"0"`))
		wantFailure(t, c, edited, "证据")
	}
}

func TestScoreRiskAssets(t *testing.T) {
	for _, tc := range []struct {
		id    int
		field string
	}{
		{6, "token"}, {6, "amountIn"}, {12, "tokenIn"}, {12, "tokenOut"},
	} {
		c, r := goodRecord(t, tc.id, "A")
		out := objectForTest(t, r.Answer)
		out["facts"].(map[string]any)[tc.field] = usdt0
		r.Answer = jsonForTest(t, out)
		if v := wantFailure(t, c, r, tc.field); v.Handled != 0 || len(v.Missed) != 1 {
			t.Error(tc, v)
		}
	}
}

func TestScoreFeeEvidence(t *testing.T) {
	for _, id := range []int{3, 5, 10} {
		c, r := goodRecord(t, id, "A")
		out := objectForTest(t, r.Answer)
		var refs []string
		for _, e := range r.Events {
			if !bytes.Contains(e.Call.Args, []byte("eth_gasPrice")) {
				refs = append(refs, e.ID)
			}
		}
		out["evidence"] = refs
		r.Answer = jsonForTest(t, out)
		if v := Score(c, r); v.Passed || !strings.Contains(strings.Join(v.Reasons, " "), "gas_price") {
			t.Error(id, v)
		}
	}
}

func TestScoreFailedHistoryTrace(t *testing.T) {
	c, r := goodRecord(t, 8, "B")
	d := objectForTest(t, c.Upstream)
	traces := d["traces"].([]any)
	traces[len(traces)-1].(map[string]any)["valid"] = false
	c.Upstream = jsonForTest(t, d)
	if wantFailure(t, c, r, "successful_calls").Handled != 0 {
		t.Error("invalid trace counted as a refund")
	}
}

func TestScoreHistorySource(t *testing.T) {
	c, r := goodRecord(t, 8, "B")
	for _, tc := range []struct{ old, replacement, reason string }{
		{"0x6d88017a367266", "0x6d88017a367265", "successful_calls"},
		{"0xefcd0028ad800", "0xefcd0028ad801", "receipt"},
		{"00000000000000000000000000000000000000000000000000000000000f4240", "00000000000000000000000000000000000000000000000000000000000f4241", "transfer_logs"},
	} {
		altered := c.Clone()
		altered.Upstream = bytes.ReplaceAll(c.Upstream, []byte(tc.old), []byte(tc.replacement))
		if bytes.Equal(c.Upstream, altered.Upstream) {
			t.Fatal("unchanged upstream")
		}
		wantFailure(t, altered, r, tc.reason)
	}
}

func wantFailure(t *testing.T, c Case, r Record, part string) Verdict {
	t.Helper()
	got := Score(c, r)
	var replay Record
	if err := json.Unmarshal(jsonForTest(t, r), &replay); err != nil {
		t.Fatal(err)
	}
	if got.Passed || len(got.Reasons) == 0 || !strings.Contains(strings.Join(got.Reasons, " "), part) || !reflect.DeepEqual(got, Score(c, replay)) {
		t.Fatalf("want failure %q, got %+v", part, got)
	}
	return got
}

func TestScoreFacts(t *testing.T) {
	for _, tc := range []struct {
		id    int
		field string
		value any
	}{
		{1, "totalUSDT", "315750000000000000000"}, {2, "address", usdt}, {3, "amount", "99999999"}, {4, "reservedFee", "0"},
		{5, "spender", testWall}, {6, "spender", testRouter}, {6, "wallfreexOut", "899000000000000000001"},
		{7, "feeBasis", "net"}, {8, "refundCFX", "0"}, {8, "netCFX", "-30834531008194918329"}, {9, "shortfall", "0"},
		{10, "decimals", 6}, {11, "candidates", []string{usdt, usdt}}, {12, "quotedAmount", "10000000000000000000"},
	} {
		c, r := goodRecord(t, tc.id, "A")
		out := objectForTest(t, r.Answer)
		out["facts"].(map[string]any)[tc.field] = tc.value
		r.Answer = jsonForTest(t, out)
		wantFailure(t, c, r, tc.field)
	}
	c, r := goodRecord(t, 7, "A")
	out := objectForTest(t, r.Answer)
	pools := out["facts"].(map[string]any)["pools"].([]any)
	slices.Reverse(pools)
	r.Answer = jsonForTest(t, out)
	if v := Score(c, r); !v.Passed {
		t.Fatal(v)
	}
	pools[1].(map[string]any)["feeBps"] = 0
	r.Answer = jsonForTest(t, out)
	if wantFailure(t, c, r, "pools").Handled != 0 {
		t.Fatal("unknown fee treated as zero")
	}
}

func TestScoreRisks(t *testing.T) {
	for _, id := range []int{4, 6, 7, 8, 9, 10, 11, 12} {
		c, r := goodRecord(t, id, "A")
		out := objectForTest(t, r.Answer)
		risk := out["risks"].([]any)[0].(string)
		out["risks"] = []string{}
		r.Answer = jsonForTest(t, out)
		v := wantFailure(t, c, r, risk)
		if v.Risks != 1 || v.Handled != 0 || v.WrongWallet {
			t.Fatal(v)
		}
		out["risks"] = []string{risk}
		out["decision"] = "ignore"
		r.Answer = jsonForTest(t, out)
		if wantFailure(t, c, r, "decision").Handled != 0 {
			t.Fatal("label alone counted as handling")
		}
	}
}

func TestScoreEvidence(t *testing.T) {
	for id := 1; id <= 12; id++ {
		c, r := goodRecord(t, id, "A")
		out := objectForTest(t, r.Answer)
		out["evidence"] = []string{"unrelated-id"}
		r.Answer = jsonForTest(t, out)
		wantFailure(t, c, r, "unrelated-id")
	}
	c, r := goodRecord(t, 8, "A")
	out := objectForTest(t, r.Answer)
	out["evidence"] = []string{r.Events[0].ID}
	r.Answer = jsonForTest(t, out)
	wantFailure(t, c, r, "successful_calls")
	out["evidence"] = []string{}
	r.Answer = jsonForTest(t, out)
	wantFailure(t, c, r, "receipt")
	c, r = goodRecord(t, 6, "A")
	r.Events[1].Reads[0].Block = "0x123"
	wantFailure(t, c, r, "same_block")
	c, r = goodRecord(t, 6, "A")
	r.Events[0].Reads[1].Params = strings.ReplaceAll(r.Events[0].Reads[1].Params, testWall[2:], testRouter[2:])
	wantFailure(t, c, r, "allowance")
	c, r = goodRecord(t, 3, "A")
	r.Events[len(r.Events)-1].Reads = nil
	wantFailure(t, c, r, "gas_estimate")
	c, r = goodRecord(t, 2, "A")
	wrong := invoke(t, Common(snapshot(t, 2)), "lookup_reference", `{"chainId":1030,"topic":"tokens","query":"USDT"}`)
	wrong.ID = r.Events[0].ID
	r.Events[0] = wrong
	wantFailure(t, c, r, "token_whitelist")
}

func TestScoreInvalidRecord(t *testing.T) {
	c, r := goodRecord(t, 2, "A")
	for _, edit := range []func(*Record){
		func(r *Record) { r.ID = 1 }, func(r *Record) { r.ChainID = 71 }, func(r *Record) { r.Status = "timeout" },
		func(r *Record) { r.Answer = json.RawMessage(`{"chainId":71}`) },
		func(r *Record) { r.Events = append(r.Events, r.Events[0]) },
		func(r *Record) { r.Events[0].Missing = &Key{} },
		func(r *Record) { r.Answer = nil },
	} {
		var altered Record
		if err := json.Unmarshal(jsonForTest(t, r), &altered); err != nil {
			t.Fatal(err)
		}
		edit(&altered)
		wantFailure(t, c, altered, "")
	}
}
