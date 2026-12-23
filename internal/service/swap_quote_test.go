package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethrpc "github.com/ethereum/go-ethereum/rpc"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
)

// Simulate the RPC boundary, including Multicall3, so quote calls exercise the
// real cache and block pinning. Router responses are independent test vectors.
type quoteRPC struct {
	id               int
	d                swappi.Deployment
	batch            abi.Method
	block, timestamp uint64
	calls            []string
	pools            map[[2]common.Address]common.Address
	reserves         map[common.Address][2]int64
	allPairs         bool
	amounts          []int64
	fault            string
	routerMethod     string
	routerPath       []string
	fixed            string
}

func newQuoteRPC(t *testing.T, id int) *quoteRPC {
	t.Helper()
	d, err := swappi.DeploymentFor(id)
	if err != nil {
		t.Fatal(err)
	}
	batch, err := abi.JSON(strings.NewReader(`[{
		"type":"function","name":"aggregate3",
		"inputs":[{"type":"tuple[]","components":[{"name":"target","type":"address"},{"name":"allowFailure","type":"bool"},{"name":"callData","type":"bytes"}]}],
		"outputs":[{"type":"tuple[]","components":[{"name":"success","type":"bool"},{"name":"returnData","type":"bytes"}]}]
	}]`))
	if err != nil {
		t.Fatal(err)
	}
	return &quoteRPC{
		id: id, d: d, batch: batch.Methods["aggregate3"], block: 55, timestamp: 1700000000,
		pools: map[[2]common.Address]common.Address{}, reserves: map[common.Address][2]int64{},
	}
}

func (r *quoteRPC) pool(a, b common.Address, x, y int64) {
	if a.Cmp(b) > 0 {
		a, b, x, y = b, a, y, x
	}
	key := [2]common.Address{a, b}
	pair, ok := r.pools[key]
	if !ok {
		pair = common.BigToAddress(big.NewInt(int64(len(r.pools) + 1)))
		r.pools[key] = pair
	}
	r.reserves[pair] = [2]int64{x, y}
}

func (r *quoteRPC) service(t *testing.T) *SwapService {
	t.Helper()
	c := swappi.NewClient(r)
	if err := c.Refresh(t.Context(), r.id); err != nil {
		t.Fatal(err)
	}
	r.calls = nil
	return NewSwapService(c, nil, r)
}

func (r *quoteRPC) Call(ctx context.Context, id int, method string, result any, args ...any) error {
	r.calls = append(r.calls, method)
	if r.id != id {
		return errors.New("unexpected chain")
	}
	hash := common.BigToHash(new(big.Int).SetUint64(r.block))
	switch method {
	case "eth_chainId":
		*result.(*hexutil.Uint64) = hexutil.Uint64(id)
	case "eth_getCode":
		if r.fault == "orphan" {
			return errors.New("orphaned")
		}
		*result.(*hexutil.Bytes) = hexutil.Bytes{1}
	case "eth_getBlockByNumber":
		data, err := json.Marshal(map[string]any{"number": hexutil.EncodeUint64(r.block), "hash": hash, "timestamp": hexutil.EncodeUint64(r.timestamp)})
		if err != nil {
			return err
		}
		return json.Unmarshal(data, result)
	case "eth_call":
		block := args[1].(ethrpc.BlockNumberOrHash)
		if block.BlockHash == nil || *block.BlockHash != hash || !block.RequireCanonical || block.BlockNumber != nil {
			return errors.New("wrong quote block")
		}
		msg := args[0].(map[string]string)
		data := hexutil.MustDecode(msg["data"])
		out := result.(*hexutil.Bytes)
		if msg["to"] == r.d.Multicall3.Hex() {
			raw, err := r.aggregate(data[4:])
			*out = raw
			return err
		}
		if msg["to"] != r.d.Router.Hex() {
			return errors.New("wrong Router")
		}
		switch hexutil.Encode(data[:4]) {
		case "0xc45a0155":
			*out = common.LeftPadBytes(r.d.Factory[:], 32)
		case "0xad5c4648":
			*out = common.LeftPadBytes(r.d.WCFX[:], 32)
		case "0xd06ca61f", "0x1f00ca74":
			if r.fault == "timeout" {
				<-ctx.Done()
				return ctx.Err()
			}
			if r.fault == "rpc" {
				return errors.New("upstream private details")
			}
			r.routerMethod = hexutil.Encode(data[:4])
			r.fixed = new(big.Int).SetBytes(data[4:36]).String()
			r.routerPath = nil
			for i := 100; i < len(data); i += 32 {
				r.routerPath = append(r.routerPath, common.BytesToAddress(data[i:i+32]).Hex())
			}
			raw := make([]byte, 64+32*len(r.amounts))
			raw[31], raw[63] = 32, byte(len(r.amounts))
			for i, v := range r.amounts {
				big.NewInt(v).FillBytes(raw[64+32*i : 96+32*i])
			}
			if r.fault == "truncated" {
				raw = raw[:len(raw)-1]
			}
			*out = raw
		default:
			return errors.New("unrecognized Router call")
		}
	default:
		return fmt.Errorf("unexpected method %s", method)
	}
	return nil
}

func (r *quoteRPC) aggregate(data []byte) ([]byte, error) {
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
	for i, c := range calls {
		if c.Target == r.d.Factory {
			a, b := common.BytesToAddress(c.CallData[4:36]), common.BytesToAddress(c.CallData[36:])
			key := [2]common.Address{a, b}
			if _, ok := r.pools[key]; !ok && r.allPairs {
				r.pool(a, b, 1, 1)
			}
			results[i] = result{true, common.LeftPadBytes(r.pools[key].Bytes(), 32)}
		} else {
			p, ok := r.reserves[c.Target]
			if !ok {
				return nil, errors.New("unknown pool")
			}
			raw := make([]byte, 96)
			big.NewInt(p[0]).FillBytes(raw[:32])
			big.NewInt(p[1]).FillBytes(raw[32:64])
			results[i] = result{true, raw}
		}
	}
	return r.batch.Outputs.Pack(results)
}

func TestQuoteSwapPaths(t *testing.T) {
	for _, tc := range []struct{ id, max, excluded int }{{71, 17, 5}, {1030, 50, 26}} {
		d, _ := swappi.DeploymentFor(tc.id)
		for _, sample := range []struct {
			a, b common.Address
			want int
		}{
			{common.HexToAddress("0x1"), common.HexToAddress("0x2"), tc.max},
			{d.Candidates[0], d.Candidates[1], tc.excluded},
		} {
			paths := swapPaths(sample.a, sample.b, d.Candidates)
			if len(paths) != sample.want {
				t.Fatalf("chain %d paths=%d", tc.id, len(paths))
			}
			seen := map[string]bool{}
			for _, path := range paths {
				key := fmt.Sprint(path)
				if len(path) < 2 || len(path) > 4 || seen[key] || path[0] != sample.a || path[len(path)-1] != sample.b {
					t.Fatalf("invalid path %v", path)
				}
				seen[key] = true
				for i, token := range path {
					if slices.Contains(path[:i], token) || (i > 0 && i < len(path)-1 && !slices.Contains(d.Candidates, token)) {
						t.Fatalf("repeated or invalid token %v", path)
					}
				}
			}
		}
	}
}

func TestQuoteSwapCFXAndRPCCost(t *testing.T) {
	for _, id := range []int{71, 1030} {
		r := newQuoteRPC(t, id)
		r.allPairs = true
		token := common.HexToAddress("0x1234")
		r.pool(r.d.WCFX, token, 1000, 2000)
		s := r.service(t)
		for i, cost := range []int{4, 3} {
			r.block++
			req := SwapQuoteRequest{ChainID: id, TokenIn: "CFX", TokenOut: token.Hex(), AmountIn: big.NewInt(100)}
			r.amounts = []int64{100, 181}
			path := []string{r.d.WCFX.Hex(), token.Hex()}
			method, fixed, quoted := "0xd06ca61f", "100", "181"
			if i == 1 {
				req.TokenIn, req.TokenOut, req.AmountIn, req.AmountOut = token.Hex(), "CFX", nil, big.NewInt(100)
				r.amounts = []int64{223, 100}
				method, quoted = "0x1f00ca74", "223"
				slices.Reverse(path)
			}
			list, err := s.QuoteSwap(t.Context(), req)
			if err != nil || len(list.Quotes) != 1 || len(list.Quotes[0].Routes) != 1 {
				t.Fatal(list, err)
			}
			got := list.Quotes[0]
			q := got.Quote
			if err != nil || len(r.calls) != cost || list.ChainID != id || q.ChainID != id || q.DEX != "swappi" || q.TokenIn != req.TokenIn || q.TokenOut != req.TokenOut ||
				q.QuotedAmount != quoted || !slices.Equal(got.Routes[0].Path, path) || !slices.Equal(r.routerPath, path) || r.fixed != fixed || r.routerMethod != method ||
				got.BlockNumber != fmt.Sprint(r.block) || got.BlockHash != common.BigToHash(new(big.Int).SetUint64(r.block)).Hex() || got.QuotedAt != r.timestamp ||
				(i == 0 && (q.AmountIn != "100" || q.AmountOut != "")) || (i == 1 && (q.AmountIn != "" || q.AmountOut != "100")) {
				t.Fatalf("quote=%+v err=%v calls=%v router=%s %s %v", got, err, r.calls, r.routerMethod, r.fixed, r.routerPath)
			}
			if len(got.Warnings) != 1 || got.Warnings[0].Type != "unlisted_token" || !strings.Contains(got.Warnings[0].Message, token.Hex()) {
				t.Fatalf("warnings=%v", got.Warnings)
			}
			r.calls = nil
		}
	}
}

func TestQuoteSwapThreeHopsBestDespiteHighImpact(t *testing.T) {
	r := newQuoteRPC(t, 71)
	a, b := common.HexToAddress("0x11"), common.HexToAddress("0x22")
	c, d := r.d.Candidates[2], r.d.Candidates[1]
	r.pool(a, b, 10000, 20000) // Less impact, but only 197 out or 240 in.
	r.pool(a, c, 1000, 2000)
	r.pool(c, d, 1000, 2000)
	r.pool(d, b, 1000, 2000)
	r.amounts = []int64{100, 181, 305, 466}
	s := r.service(t)
	for _, exactIn := range []bool{true, false} {
		req := SwapQuoteRequest{ChainID: 71, TokenIn: a.Hex(), TokenOut: b.Hex()}
		want, asset := "466", b.Hex()
		theory, difference := "receive 466 versus 800 at", "shortfall is 334."
		if exactIn {
			req.AmountIn = big.NewInt(100)
		} else {
			req.AmountOut = big.NewInt(466)
			want, asset = "100", a.Hex()
			// The theoretical payment is 466/8 and the extra payment is 334/8.
			theory, difference = "pay 100 versus between 58 and 59 at", "extra payment is between 41 and 42."
		}
		list, err := s.QuoteSwap(t.Context(), req)
		if err != nil || len(list.Quotes) != 1 || len(list.Quotes[0].Routes) != 1 {
			t.Fatal(list, err)
		}
		got := list.Quotes[0]
		if err != nil || got.Quote.QuotedAmount != want || !slices.Equal(got.Routes[0].Path, []string{a.Hex(), c.Hex(), d.Hex(), b.Hex()}) ||
			got.PriceImpactPercent != "41.7500" || len(got.Warnings) != 3 || got.Warnings[2].Type != "high_price_impact" {
			t.Fatalf("quote=%+v err=%v", got, err)
		}
		for _, part := range []string{asset, theory, difference, "41.7500%", "slippage", "smaller"} {
			if !strings.Contains(got.Warnings[2].Message, part) {
				t.Fatalf("missing %q in %v", part, got.Warnings)
			}
		}
	}
	// A wrong intermediate amount must invalidate the whole quote even if both endpoints match.
	r.amounts[1]++
	req := SwapQuoteRequest{ChainID: 71, TokenIn: a.Hex(), TokenOut: b.Hex(), AmountIn: big.NewInt(100)}
	_, err := s.QuoteSwap(t.Context(), req)
	if err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("err=%v", err)
	}
}

func TestQuoteSwapTieAndSameSymbol(t *testing.T) {
	r := newQuoteRPC(t, 71)
	// These are two different whitelisted USDC contracts on testnet.
	a, b := common.HexToAddress("0x349298b0e20df67defd6efb8f3170cf4a32722ef"), common.HexToAddress("0xfbef97434ffd0587e5a1c88efd5f7bdc405ba6fa")
	for _, mid := range r.d.Candidates[2:] {
		r.pool(a, mid, 1000, 2000)
		r.pool(mid, b, 1000, 2000)
	}
	r.amounts = []int64{100, 181, 305}
	s := r.service(t)
	for _, direct := range []bool{false, true} {
		path := []string{a.Hex(), r.d.Candidates[3].Hex(), b.Hex()} // smaller address even though configured last
		if direct {
			r.pool(a, b, 1000, 3363)
			r.amounts = []int64{100, 305}
			path = []string{a.Hex(), b.Hex()}
		}
		for _, exactIn := range []bool{true, false} {
			req := SwapQuoteRequest{ChainID: 71, TokenIn: a.Hex(), TokenOut: b.Hex()}
			if exactIn {
				req.AmountIn = big.NewInt(100)
			} else {
				req.AmountOut = big.NewInt(305)
			}
			list, err := s.QuoteSwap(t.Context(), req)
			if err != nil || len(list.Quotes) != 1 || len(list.Quotes[0].Routes) != 1 {
				t.Fatal(list, err)
			}
			got := list.Quotes[0]
			if err != nil || !slices.Equal(got.Routes[0].Path, path) || slices.ContainsFunc(got.Warnings, func(w SwapWarning) bool { return w.Type == "unlisted_token" }) {
				t.Fatalf("quote=%+v err=%v", got, err)
			}
		}
	}
}

func TestQuoteSwapImpactBoundary(t *testing.T) {
	r := newQuoteRPC(t, 1030)
	a, b := r.d.Candidates[0], r.d.Candidates[1]
	s := r.service(t)
	for _, tc := range []struct {
		reserve, in, out int64
		exactIn, high    bool
	}{
		{1149650, 200000, 169999, true, true}, {1149662, 200000, 170000, true, false}, {1149730, 200000, 170001, true, false},
		{1149650, 200001, 170000, false, true}, {1149662, 200000, 170000, false, false}, {1149700, 199999, 170000, false, false},
		// Even if the displayed rate rounds to 15.0000%, the exact comparison must warn.
		{1149661016, 200000000, 169999999, true, true}, {1149661016, 200000001, 170000000, false, true},
	} {
		r.pool(a, b, tc.reserve, tc.reserve)
		r.amounts = []int64{tc.in, tc.out}
		req := SwapQuoteRequest{ChainID: 1030, TokenIn: "CFX", TokenOut: b.Hex()}
		if tc.exactIn {
			req.AmountIn = big.NewInt(tc.in)
		} else {
			req.AmountOut = big.NewInt(tc.out)
		}
		list, err := s.QuoteSwap(t.Context(), req)
		if err != nil || len(list.Quotes) != 1 || len(list.Quotes[0].Routes) != 1 {
			t.Fatal(list, err)
		}
		got := list.Quotes[0]
		high := slices.ContainsFunc(got.Warnings, func(w SwapWarning) bool { return w.Type == "high_price_impact" })
		if err != nil || high != tc.high || (tc.reserve == 1149662 && got.PriceImpactPercent != "15.0000") {
			t.Fatalf("case=%+v quote=%+v err=%v", tc, got, err)
		}
	}
}

func TestQuoteSwapImpactBelowOneUnit(t *testing.T) {
	r := newQuoteRPC(t, 71)
	a, b := r.d.Candidates[0], r.d.Candidates[1]
	r.pool(a, b, 10, 15)
	r.amounts = []int64{1, 1}
	s := r.service(t)
	for _, req := range []SwapQuoteRequest{
		{71, "CFX", b.Hex(), big.NewInt(1), nil, ""},
		{71, "CFX", b.Hex(), nil, big.NewInt(1), ""},
	} {
		list, err := s.QuoteSwap(t.Context(), req)
		if err != nil || len(list.Quotes) != 1 || len(list.Quotes[0].Routes) != 1 {
			t.Fatal(list, err)
		}
		got := list.Quotes[0]
		// Theoretical receipt 3/2 or payment 2/3. Both differences are positive and under one unit.
		theory, difference := "receive 1 versus between 1 and 2 at", "shortfall is less than 1."
		if req.AmountOut != nil {
			theory, difference = "pay 1 versus less than 1 at", "extra payment is less than 1."
		}
		if err != nil || len(got.Warnings) != 1 || got.PriceImpactPercent != "33.3333" ||
			!strings.Contains(got.Warnings[0].Message, theory) || !strings.Contains(got.Warnings[0].Message, difference) {
			t.Fatalf("quote=%+v err=%v", got, err)
		}
	}
}

func TestQuoteSwapPairBalanceLimit(t *testing.T) {
	a, mid, b := common.HexToAddress("0x01"), common.HexToAddress("0x02"), common.HexToAddress("0x03")
	// The second pair can accept exactly 100 more units. The Router's amount
	// formulas still return positive values for 101, but Pair._update reverts.
	nearLimit := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 112), big.NewInt(101))
	snapshot := swappi.Snapshot{
		Candidates: []common.Address{mid},
		Pairs: []swappi.Pair{
			{Token0: a, Token1: mid, Reserve0: big.NewInt(10000), Reserve1: big.NewInt(10000)},
			{Token0: mid, Token1: b, Reserve0: nearLimit, Reserve1: nearLimit},
			{Token0: a, Token1: b, Reserve0: big.NewInt(10000), Reserve1: big.NewInt(5000)},
		},
	}
	for _, tc := range []struct {
		exactIn     bool
		fixed, want int64
		fits        bool
	}{
		{true, 102, 99, true}, {true, 103, 50, false},
		{false, 99, 102, true}, {false, 100, 205, false},
	} {
		path := []common.Address{a, b}
		if tc.fits {
			path = []common.Address{a, mid, b}
		}
		got, err := bestSwapRoute(snapshot, a, b, big.NewInt(tc.fixed), tc.exactIn)
		if err != nil || !slices.Equal(got.path, path) || got.quoted(tc.exactIn).Int64() != tc.want {
			t.Errorf("case=%+v path=%v amounts=%v err=%v", tc, got.path, got.amounts, err)
		}
		if !tc.fits {
			only := snapshot
			only.Pairs = only.Pairs[:2]
			if _, err := bestSwapRoute(only, a, b, big.NewInt(tc.fixed), tc.exactIn); err == nil || !strings.Contains(err.Error(), "insufficient liquidity") {
				t.Errorf("only an overflowing route exists for %+v, err=%v", tc, err)
			}
		}
	}
}

func TestQuoteSwapInvalidBeforeRPC(t *testing.T) {
	r := newQuoteRPC(t, 71)
	s := r.service(t)
	token := r.d.Candidates[1].Hex()
	one := big.NewInt(1)
	for _, req := range []SwapQuoteRequest{
		{0, "CFX", token, one, nil, ""}, {1, "CFX", token, one, nil, ""}, {71, "CFX", token, nil, nil, ""}, {71, "CFX", token, one, one, ""},
		{71, "CFX", token, new(big.Int), nil, ""}, {71, "CFX", token, nil, big.NewInt(-1), ""},
		{71, "CFX", token, nil, new(big.Int).Lsh(one, 256), ""}, {71, "CFX", token, new(big.Int).Lsh(one, 256), nil, ""},
		{71, token, strings.ToLower(token), one, nil, ""}, {71, "CFX", r.d.WCFX.Hex(), one, nil, ""},
		{71, "CFX", "USDT", one, nil, ""}, {71, common.Address{}.Hex(), token, one, nil, ""}, {71, token[2:], "CFX", one, nil, ""},
	} {
		if _, err := s.QuoteSwap(t.Context(), req); err == nil || len(r.calls) > 0 {
			t.Fatalf("req=%+v err=%v calls=%v", req, err, r.calls)
		}
	}
}

func TestQuoteSwapFailures(t *testing.T) {
	for _, tc := range []struct{ fault, reason string }{
		{"absent", "no Swappi route"}, {"disconnected", "no Swappi route"}, {"empty", "insufficient liquidity"}, {"dust", "insufficient liquidity"},
		{"too much", "insufficient liquidity"}, {"rpc", "cannot read"}, {"truncated", "mismatch"}, {"inconsistent", "mismatch"},
	} {
		t.Run(tc.fault, func(t *testing.T) {
			r := newQuoteRPC(t, 71)
			a, b := r.d.Candidates[0], r.d.Candidates[1]
			req := SwapQuoteRequest{ChainID: 71, TokenIn: "CFX", TokenOut: b.Hex(), AmountIn: big.NewInt(100)}
			r.fault = tc.fault
			r.amounts = []int64{100, 181}
			switch tc.fault {
			case "absent":
			case "disconnected":
				r.pool(a, r.d.Candidates[2], 0, 0)
			case "empty":
				r.pool(a, b, 0, 0)
			case "dust":
				r.pool(a, b, 1000, 1)
			default:
				r.pool(a, b, 1000, 2000)
				if tc.fault == "too much" {
					req.AmountIn = nil
					req.AmountOut = big.NewInt(2000)
				}
				if tc.fault == "inconsistent" {
					r.amounts[1]++
				}
			}
			got, err := r.service(t).QuoteSwap(t.Context(), req)
			if err == nil || !strings.Contains(err.Error(), tc.reason) || strings.Contains(err.Error(), "private") || len(got.Quotes) != 0 {
				t.Fatalf("quote=%v err=%v", got, err)
			}
		})
	}
}
