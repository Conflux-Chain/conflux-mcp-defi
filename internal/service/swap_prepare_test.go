package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/v3test"
)

func TestSwapLimit(t *testing.T) {
	for exactIn, want := range map[bool]string{true: "996", false: "1006"} {
		got, err := swapLimit(big.NewInt(1001), 50, exactIn)
		if err != nil || got.String() != want {
			t.Fatalf("exactIn=%t got=%v err=%v", exactIn, got, err)
		}
	}
}

func TestSwapLimitBoundaries(t *testing.T) {
	max := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	for _, exactIn := range []bool{true, false} {
		got, err := swapLimit(max, 0, exactIn)
		if err != nil || got.Cmp(max) != 0 || max.BitLen() != 256 {
			t.Fatalf("zero slippage got=%v err=%v", got, err)
		}
		got, err = swapLimit(big.NewInt(1), 5000, exactIn)
		if err != nil || got.String() != "1" {
			t.Fatalf("one unit got=%v err=%v", got, err)
		}
		for _, v := range []*big.Int{nil, new(big.Int), big.NewInt(-1), new(big.Int).Lsh(big.NewInt(1), 256)} {
			if _, err := swapLimit(v, 50, exactIn); err == nil {
				t.Fatalf("accepted %v", v)
			}
		}
	}
	if _, err := swapLimit(max, 1, false); err == nil {
		t.Fatal("accepted uint256 overflow")
	}
}

// Only simulate the reads after QuoteSwap. Keep the actual pricing, allowance
// decoding and fee calculation in the call to PrepareSwap.
type swapAccountRPC struct {
	r                       *quoteRPC
	owner                   common.Address
	token                   string
	cfx, balance, allowance int64
	gasPrice                uint64
	calls                   []string
	fault                   string
	erc20Result             map[string]string
	estimate                evmTransaction
	settlement              int64
	cancelAfterEstimate     context.CancelFunc
}

func (p *swapAccountRPC) Call(ctx context.Context, id int, method string, result any, args ...any) error {
	if id != p.r.id {
		return errors.New("unexpected network")
	}
	var raw string
	switch method {
	case "eth_getBlockByNumber":
		return p.r.Call(ctx, id, method, result, args...)
	case "eth_getBalance":
		if args[0] != p.owner.Hex() || args[1] != "latest" {
			return errors.New("wrong owner or block")
		}
		raw = fmt.Sprintf("0x%x", p.cfx)
	case "eth_getCode":
		if args[0] != p.token || args[1] != "latest" {
			return errors.New("wrong contract or block")
		}
		raw = "0x6000"
	case "eth_call":
		tx := args[0].(evmTransaction)
		if tx.To != p.token || args[1] != "latest" {
			return errors.New("wrong token or block")
		}
		switch tx.Data {
		case fmt.Sprintf("0x70a08231%064x", p.owner.Big()):
			method = "balanceOf"
			raw = fmt.Sprintf("0x%064x", p.balance)
		case fmt.Sprintf("0xdd62ed3e%064x%064x", p.owner.Big(), p.r.d.Router.Big()):
			method = "allowance"
			raw = fmt.Sprintf("0x%064x", p.allowance)
		default:
			return errors.New("unexpected call")
		}
		if result, ok := p.erc20Result[method]; ok {
			raw = result
		}
	case "eth_estimateGas":
		p.estimate = args[0].(evmTransaction)
		// Simulate the Router's inclusive token-to-token limits at execution.
		if p.settlement > 0 {
			data := hexutil.MustDecode(p.estimate.Data)
			limit := new(big.Int).SetBytes(data[36:68])
			cmp := big.NewInt(p.settlement).Cmp(limit)
			if (hexutil.Encode(data[:4]) == "0x38ed1739" && cmp < 0) || (hexutil.Encode(data[:4]) == "0x8803dbee" && cmp > 0) {
				return errors.New("private Router revert")
			}
		}
		raw = "0x5208"
	case "eth_gasPrice":
		if p.cancelAfterEstimate != nil {
			p.cancelAfterEstimate()
		}
		raw = hexutil.EncodeUint64(p.gasPrice)
	default:
		return errors.New("unexpected method")
	}
	p.calls = append(p.calls, method)
	if p.fault == method {
		return errors.New("private upstream error")
	}
	*result.(*string) = raw
	return nil
}

func prepareFixture(t *testing.T, id int, nativeIn, nativeOut, exactIn bool) (*SwapService, *swapAccountRPC, SwapQuote) {
	t.Helper()
	r := newQuoteRPC(t, id)
	r.timestamp = uint64(time.Now().Unix())
	a, b := common.HexToAddress("0x1234"), common.HexToAddress("0xabcd")
	req := SwapQuoteRequest{ChainID: id, TokenIn: a.Hex(), TokenOut: b.Hex()}
	if nativeIn {
		a, req.TokenIn = r.d.WCFX, "CFX"
	}
	if nativeOut {
		b, req.TokenOut = r.d.WCFX, "CFX"
	}
	if exactIn {
		req.AmountIn = big.NewInt(100)
	} else {
		req.AmountOut = big.NewInt(181)
	}
	r.pool(a, b, 1000, 2000)
	r.amounts = []int64{100, 181}
	s := r.service(t)
	p := &swapAccountRPC{r: r, owner: common.HexToAddress("0xaabb"), token: a.Hex(), cfx: 50501, balance: 1000, allowance: 1000, gasPrice: 2}
	s.source = p
	result, err := s.QuoteSwap(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	r.calls = nil
	return s, p, result.Quotes[0].Quote
}

func TestPrepareSwapReady(t *testing.T) {
	for _, tc := range []struct {
		id                           int
		nativeIn, nativeOut, exactIn bool
		selector, value              string
	}{
		{71, true, false, true, "0x7ff36ab5", "0x64"},
		{1030, true, false, false, "0xfb3bdb41", "0x65"},
		{71, false, true, true, "0x18cbafe5", ""},
		{1030, false, true, false, "0x4a25d94a", ""},
		{71, false, false, true, "0x38ed1739", ""},
		{1030, false, false, false, "0x8803dbee", ""},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			s, p, q := prepareFixture(t, tc.id, tc.nativeIn, tc.nativeOut, tc.exactIn)
			p.r.block++
			p.r.timestamp++
			wantIn := int64(100)
			minOut, maxIn := "180", ""
			if !tc.exactIn {
				wantIn, minOut, maxIn = 101, "", "101"
			}
			p.cfx, p.balance, p.allowance = 50400, wantIn, wantIn
			if tc.nativeIn {
				p.cfx += wantIn
			}
			got, err := s.PrepareSwap(t.Context(), tc.id, p.owner, q, 100)
			if err != nil || got.Status != "ready" || got.ChainID != tc.id || got.From != p.owner.Hex() || got.WalletRequest == nil || got.WalletRequest.Method != "eth_sendTransaction" || len(got.WalletRequest.Params) != 1 || got.ApprovalArgs != nil {
				t.Fatalf("result=%+v err=%v", got, err)
			}
			if got.BlockNumber != "56" || got.QuotedAt != p.r.timestamp || got.Deadline != p.r.timestamp+1800 || got.AmountIn != "100" || got.AmountOut != "181" || got.AmountOutMin != minOut || got.AmountInMax != maxIn || got.SlippageBps != 100 {
				t.Fatalf("preview=%+v", got)
			}
			if got.BalanceCheck == nil || !got.BalanceCheck.Sufficient || got.BalanceCheck.Required != fmt.Sprint(p.cfx) || got.BalanceCheck.Balance != fmt.Sprint(p.cfx) || got.FeeEstimate == nil || got.FeeEstimate.ReservedFee != "50400" {
				t.Fatalf("checks=%+v fees=%+v", got.BalanceCheck, got.FeeEstimate)
			}
			if tc.nativeIn {
				if slices.Contains(p.calls, "allowance") || slices.Contains(p.calls, "balanceOf") || got.CurrentAllowance != "" || got.RequiredAllowance != "" {
					t.Fatalf("CFX calls=%v", p.calls)
				}
			} else if got.BalanceCheck.TokenRequired != fmt.Sprint(wantIn) || got.RequiredAllowance != fmt.Sprint(wantIn) || got.CurrentAllowance != got.RequiredAllowance {
				t.Fatalf("allowance mismatch: %+v", got)
			}
			tx := got.WalletRequest.Params[0]
			if tx != WalletTransaction(p.estimate) || tx.To != p.r.d.Router.Hex() || tx.From != p.owner.Hex() || tx.Value != tc.value || !strings.HasPrefix(tx.Data, tc.selector) {
				t.Fatalf("tx=%+v estimate=%+v", tx, p.estimate)
			}
			data := hexutil.MustDecode(tx.Data)
			head := 2
			if tc.nativeIn {
				head = 1
			}
			word := func(i int) *big.Int { return new(big.Int).SetBytes(data[4+32*i : 4+32*(i+1)]) }
			if word(head+1).Cmp(p.owner.Big()) != 0 || word(head+2).Uint64() != got.Deadline || word(head+3).Int64() != 2 || word(head+4).Cmp(common.HexToAddress(got.Routes[0].Path[0]).Big()) != 0 || word(head+5).Cmp(common.HexToAddress(got.Routes[0].Path[1]).Big()) != 0 {
				t.Fatalf("wrong recipient, deadline or path: %s", tx.Data)
			}
			want := []int64{100, 180}
			if !tc.exactIn {
				want = []int64{181, 101}
			}
			if tc.nativeIn {
				if tc.exactIn {
					want = want[1:]
				} else {
					want = want[:1]
				}
			}
			for i, v := range want {
				if word(i).Int64() != v {
					t.Fatalf("amount %d = %v, want %d", i, word(i), v)
				}
			}
		})
	}
}

func TestPrepareSwapRequoteAndApprovalRetry(t *testing.T) {
	s, p, q := prepareFixture(t, 71, false, true, true)
	q.AmountIn = "1000"
	p.r.amounts = []int64{1000, 998}
	p.allowance = 42
	for _, old := range []string{"997", "999"} {
		q.QuotedAmount = old
		next, err := s.PrepareSwap(t.Context(), 71, p.owner, q, 101)
		if err != nil || next.Status != "quote_updated" || next.Quote.QuotedAmount != "998" || len(p.calls) > 0 {
			t.Fatalf("quote=%+v err=%v calls=%v", next, err, p.calls)
		}
		checkSwapStatus(t, next)
		q = next.Quote
	}
	approval, err := s.PrepareSwap(t.Context(), 71, p.owner, q, 101)
	if err != nil || approval.Status != "approval_required" || approval.CurrentAllowance != "42" || approval.RequiredAllowance != "1000" || approval.ApprovalArgs == nil || slices.Contains(p.calls, "eth_estimateGas") {
		t.Fatalf("approval=%+v err=%v calls=%v", approval, err, p.calls)
	}
	args := approval.ApprovalArgs
	if args.ChainID != 71 || args.Owner != p.owner.Hex() || args.Spender != p.r.d.Router.Hex() || args.Token != q.TokenIn || args.Amount != "1000" {
		t.Fatalf("args=%+v", args)
	}
	checkSwapStatus(t, approval)

	p.calls = nil
	p.allowance = 1000
	p.r.block++
	p.r.pool(common.HexToAddress(q.TokenIn), p.r.d.WCFX, 1000, 2002)
	p.r.amounts = []int64{1000, 999}
	next, err := s.PrepareSwap(t.Context(), 71, p.owner, approval.Quote, 101)
	if err != nil || next.Status != "quote_updated" || next.Quote.QuotedAmount != "999" || len(p.calls) > 0 {
		t.Fatalf("retry=%+v err=%v calls=%v", next, err, p.calls)
	}
	checkSwapStatus(t, next)
	p.r.timestamp += 100
	ready, err := s.PrepareSwap(t.Context(), 71, p.owner, next.Quote, 101)
	if err != nil || ready.Status != "ready" || ready.CurrentAllowance != "1000" || ready.Deadline != p.r.timestamp+1800 {
		t.Fatalf("ready=%+v err=%v", ready, err)
	}
	checkSwapStatus(t, ready)
}

func checkSwapStatus(t *testing.T, got SwapPreparation) {
	t.Helper()
	for _, kind := range []string{"high_price_impact", "unlisted_token", "high_slippage"} {
		if !slices.ContainsFunc(got.Warnings, func(w SwapWarning) bool { return w.Type == kind && w.Message != "" }) {
			t.Fatalf("warnings=%v", got.Warnings)
		}
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["chainId"]) != "71" || fields["quote"] == nil || fields["warnings"] == nil || fields["priceImpactPercent"] == nil || fields["quotedAt"] == nil || fields["SwapOffer"] != nil {
		t.Fatalf("unexpected JSON: %s", raw)
	}
	for _, key := range []string{"walletRequest", "balanceCheck", "feeEstimate", "deadline", "amountIn", "amountOut", "amountOutMin"} {
		if (fields[key] != nil) != (got.Status == "ready") {
			t.Fatalf("unexpected %s for %s: %s", key, got.Status, raw)
		}
	}
	if (fields["approvalArgs"] != nil) != (got.Status == "approval_required") {
		t.Fatalf("unexpected approvalArgs in %s", raw)
	}
}

func TestPrepareSwapUsesFreshPath(t *testing.T) {
	s, p, q := prepareFixture(t, 71, false, false, true)
	a, b, mid := common.HexToAddress(q.TokenIn), common.HexToAddress(q.TokenOut), p.r.d.WCFX
	p.r.pool(a, b, 1000, 1000)
	p.r.pool(a, mid, 1000, 2000)
	p.r.pool(mid, b, 1000, 2000)
	p.r.amounts = []int64{100, 181, 305}
	q.QuotedAmount = "305"
	got, err := s.PrepareSwap(t.Context(), 71, p.owner, q, 50)
	if err != nil || got.Status != "ready" || !slices.Equal(got.Routes[0].Path, []string{a.Hex(), mid.Hex(), b.Hex()}) {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	data := hexutil.MustDecode(got.WalletRequest.Params[0].Data)
	if len(data) != 4+9*32 || common.BytesToAddress(data[4+7*32:4+8*32]) != mid {
		t.Fatalf("old path was used: %x", data)
	}
}

func TestPrepareSwapCancelledAfterEstimate(t *testing.T) {
	s, p, q := prepareFixture(t, 71, true, false, true)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p.cancelAfterEstimate = cancel
	got, err := s.PrepareSwap(ctx, 71, p.owner, q, 100)
	if err == nil || got.WalletRequest != nil {
		t.Fatalf("request returned after cancellation: status=%s err=%v", got.Status, err)
	}
}

func TestPrepareSwapRejectsMalformedERC20Results(t *testing.T) {
	for method, field := range map[string]string{"balanceOf": "balance", "allowance": "allowance"} {
		for name, raw := range map[string]string{
			"short":    "0x03e8",
			"31 bytes": "0x" + strings.Repeat("00", 29) + "03e8",
			"33 bytes": "0x" + strings.Repeat("00", 31) + "03e8",
			"signed":   "0x+" + strings.Repeat("0", 60) + "3e8",
			"non-hex":  "0x" + strings.Repeat("0", 63) + "g",
		} {
			t.Run(method+"/"+name, func(t *testing.T) {
				s, p, q := prepareFixture(t, 71, false, true, true)
				p.erc20Result = map[string]string{method: raw}
				got, err := s.PrepareSwap(t.Context(), 71, p.owner, q, 50)
				if err == nil || !strings.Contains(err.Error(), field) || strings.Contains(err.Error(), raw) ||
					got.Status != "" || got.WalletRequest != nil || slices.Contains(p.calls, "eth_estimateGas") {
					t.Fatalf("status=%s err=%v calls=%v", got.Status, err, p.calls)
				}
			})
		}
	}
}

func TestPrepareSwapExactOutputApproval(t *testing.T) {
	s, p, q := prepareFixture(t, 1030, false, true, false)
	p.allowance = 100
	for _, prior := range []string{"99", "101"} {
		q.QuotedAmount = prior
		got, err := s.PrepareSwap(t.Context(), 1030, p.owner, q, 100)
		if err != nil || got.Status != "quote_updated" || got.Quote.QuotedAmount != "100" || len(p.calls) > 0 || got.WalletRequest != nil {
			t.Fatalf("quote=%+v err=%v calls=%v", got, err, p.calls)
		}
	}
	q.QuotedAmount = "00100"
	got, err := s.PrepareSwap(t.Context(), 1030, p.owner, q, 100)
	if err != nil || got.Status != "approval_required" || got.ApprovalArgs == nil ||
		got.ApprovalArgs.Amount != "101" || got.ApprovalArgs.Spender != p.r.d.Router.Hex() || got.WalletRequest != nil {
		t.Fatalf("expected approval for maximum input: %+v err=%v", got, err)
	}
}

func TestPrepareSwapSlippageWarnings(t *testing.T) {
	s, p, q := prepareFixture(t, 71, true, false, false)
	p.cfx = 60000
	for _, tc := range []struct {
		bps  int
		want string
	}{{0, "low_slippage"}, {4, "low_slippage"}, {5, ""}, {100, ""}, {101, "high_slippage"}, {5000, "high_slippage"}} {
		got, err := s.PrepareSwap(t.Context(), 71, p.owner, q, tc.bps)
		if err != nil || got.Status != "ready" || got.SlippageBps != tc.bps {
			t.Fatalf("got=%+v err=%v", got, err)
		}
		var slippage string
		for _, w := range got.Warnings {
			if strings.Contains(w.Type, "slippage") {
				slippage = w.Type
			}
		}
		if slippage != tc.want {
			t.Errorf("bps=%d warnings=%v", tc.bps, got.Warnings)
		}
	}
}

func TestPrepareSwapSettlementLimit(t *testing.T) {
	for _, tc := range []struct {
		exactIn    bool
		settlement int64
		valid      bool
	}{{true, 180, true}, {true, 179, false}, {false, 101, true}, {false, 102, false}} {
		s, p, q := prepareFixture(t, 71, false, false, tc.exactIn)
		p.settlement = tc.settlement
		got, err := s.PrepareSwap(t.Context(), 71, p.owner, q, 100)
		if (err == nil) != tc.valid || (got.WalletRequest != nil) != tc.valid || strings.Contains(fmt.Sprint(err), "private") {
			t.Fatalf("case=%+v got=%+v err=%v", tc, got, err)
		}
	}
}

func TestPrepareSwapFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		native bool
		change func(*swapAccountRPC)
		reason string
	}{
		{"token short", false, func(p *swapAccountRPC) { p.balance = 100; p.allowance = 0 }, "short by 1"},
		{"fee short", false, func(p *swapAccountRPC) { p.cfx = 50399 }, "short by 1"},
		{"native short", true, func(p *swapAccountRPC) { p.cfx = 100 }, "short by 1"},
		{"native and fee", true, func(p *swapAccountRPC) { p.cfx = 50500 }, "short by 1"},
		{"balance read", false, func(p *swapAccountRPC) { p.fault = "balanceOf" }, "balance"},
		{"allowance read", false, func(p *swapAccountRPC) { p.fault = "allowance" }, "allowance"},
		{"native read", true, func(p *swapAccountRPC) { p.fault = "eth_getBalance" }, "balance"},
		{"estimate", false, func(p *swapAccountRPC) { p.fault = "eth_estimateGas" }, "estimate"},
		{"gas price", true, func(p *swapAccountRPC) { p.fault = "eth_gasPrice" }, "gas price"},
		{"zero gas price with only native value", true, func(p *swapAccountRPC) { p.gasPrice, p.cfx = 0, 101 }, "gas price"},
		{"zero gas price with no CFX for token swap", false, func(p *swapAccountRPC) { p.gasPrice, p.cfx = 0, 0 }, "gas price"},
		{"expired", true, func(p *swapAccountRPC) { p.r.timestamp -= 1801 }, "expired"},
		{"overflow", true, func(p *swapAccountRPC) { p.r.timestamp = ^uint64(0) }, "deadline"},
		{"recheck", true, func(p *swapAccountRPC) { p.r.fault = "rpc" }, "cannot read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, q := prepareFixture(t, 71, tc.native, false, false)
			tc.change(p)
			got, err := s.PrepareSwap(t.Context(), 71, p.owner, q, 100)
			if err == nil || !strings.Contains(err.Error(), tc.reason) || strings.Contains(err.Error(), "private") || got.WalletRequest != nil || got.Status != "" {
				t.Fatalf("got=%+v err=%v", got, err)
			}
			if tc.name == "token short" && (slices.Contains(p.calls, "allowance") || !strings.Contains(err.Error(), q.TokenIn)) {
				t.Fatalf("calls=%v err=%v", p.calls, err)
			}
		})
	}
}

func TestPrepareSwapInvalidBeforeRPC(t *testing.T) {
	s, p, q := prepareFixture(t, 71, true, false, true)
	for _, change := range []func(*SwapQuote){
		func(q *SwapQuote) { q.ChainID = 1030 },
		func(q *SwapQuote) { q.DEX = "other" }, func(q *SwapQuote) { q.DEX = "" }, func(q *SwapQuote) { q.DEX = "all" },
		func(q *SwapQuote) { q.AmountIn = "" },
		func(q *SwapQuote) { q.AmountOut = "1" },
		func(q *SwapQuote) { q.AmountIn = "+1" },
		func(q *SwapQuote) { q.AmountIn = "0" },
		func(q *SwapQuote) { q.AmountIn = new(big.Int).Lsh(big.NewInt(1), 256).String() },
		func(q *SwapQuote) { q.QuotedAmount = "0" },
		func(q *SwapQuote) { q.QuotedAmount = "2e0" },
		func(q *SwapQuote) { q.TokenIn = "BTC" },
		func(q *SwapQuote) { q.TokenOut = common.Address{}.Hex() },
	} {
		bad := q
		change(&bad)
		if got, err := s.PrepareSwap(t.Context(), 71, p.owner, bad, 50); err == nil || got.WalletRequest != nil || len(p.r.calls)+len(p.calls) > 0 {
			t.Fatalf("quote=%+v err=%v calls=%v", bad, err, p.r.calls)
		}
	}
	for _, tc := range []struct {
		owner common.Address
		bps   int
	}{{common.Address{}, 0}, {p.owner, -1}, {p.owner, 5001}} {
		if got, err := s.PrepareSwap(t.Context(), 71, tc.owner, q, tc.bps); err == nil || got.WalletRequest != nil || len(p.r.calls)+len(p.calls) > 0 {
			t.Fatalf("case=%+v err=%v", tc, err)
		}
	}
}

func TestSwapLimitsByRoute(t *testing.T) {
	for _, tc := range []struct {
		exactIn    bool
		a, b, want int64
	}{
		{true, 100, 100, 200},
		{false, 100, 100, 200},
		{false, 5170303217666856476, 2768955689132637462, 7978955201333491407},
	} {
		_, got, err := swapLimits([]*big.Int{big.NewInt(tc.a), big.NewInt(tc.b)}, 50, tc.exactIn)
		if err != nil || got.Cmp(big.NewInt(tc.want)) != 0 {
			t.Fatalf("got=%v err=%v", got, err)
		}
	}
}

func TestSwapLimitsOverflow(t *testing.T) {
	max := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	for _, in := range []bool{true, false} {
		if _, _, err := swapLimits([]*big.Int{max, big.NewInt(1)}, 0, in); err == nil {
			t.Fatal("accepted overflow")
		}
	}
}

func TestPrepareSwapWallFreeX(t *testing.T) {
	for _, exactIn := range []bool{true, false} {
		for _, native := range []string{"in", "out", "neither"} {
			s, p, q := prepareFixture(t, 71, native == "in", native == "out", exactIn)
			vr := v3test.New(t, 71, common.HexToHash("0x37"), p.r)
			vr.In, vr.Out = swapToken(q.TokenIn, p.r.d.WCFX), swapToken(q.TokenOut, p.r.d.WCFX)
			var fallback atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if fallback.Load() {
					w.WriteHeader(429)
					return
				}
				fmt.Fprint(w, vr.Candidate(true))
			}))
			defer srv.Close()
			s.wall = wallfreex.NewClient(vr, nil, srv.URL)
			if err := s.wall.Verify(t.Context(), 71); err != nil {
				t.Fatal(err)
			}
			p.r.d.Router = vr.D.Router
			p.cfx, p.balance, p.allowance = 51407, 1007, 1007
			q.DEX = "wallfreex"
			if exactIn {
				q.AmountIn = "1000"
				q.QuotedAmount = "997"
			} else {
				q.AmountOut = "1000"
				q.QuotedAmount = "1003"
			}
			if native != "in" {
				p.allowance = 0
				approval, err := s.PrepareSwap(t.Context(), 71, p.owner, q, 50)
				if err != nil || approval.Status != "approval_required" || approval.WalletRequest != nil || approval.ApprovalArgs.Spender != vr.D.Router.Hex() || approval.ApprovalArgs.Amount != map[bool]string{true: "1000", false: "1007"}[exactIn] {
					t.Fatal(approval, err)
				}
				p.allowance = 1007
			}
			ready, err := s.PrepareSwap(t.Context(), 71, p.owner, q, 50)
			if err != nil || ready.Status != "ready" || ready.WalletRequest == nil || len(ready.Routes) != 2 || ready.Deadline != p.r.timestamp+1800 {
				t.Fatal(ready, err)
			}
			tx := ready.WalletRequest.Params[0]
			value := ""
			if native == "in" {
				value = map[bool]string{true: "0x3e8", false: "0x3ef"}[exactIn]
			}
			if tx.To != vr.D.Router.Hex() || tx.Value != value || !strings.HasPrefix(tx.Data, "0xac9650d8") || tx.Data != p.estimate.Data || exactIn && ready.AmountOutMin != "993" || !exactIn && ready.AmountInMax != "1007" {
				t.Fatal(ready, tx)
			}
			fallback.Store(true)
			changed, err := s.PrepareSwap(t.Context(), 71, p.owner, q, 50)
			if err != nil || changed.Status != "quote_updated" || changed.WalletRequest != nil || len(changed.Routes) != 1 || !slices.ContainsFunc(changed.Warnings, func(w SwapWarning) bool { return w.Type == "route_fallback" }) {
				t.Fatal(changed, err)
			}
		}
	}
}
