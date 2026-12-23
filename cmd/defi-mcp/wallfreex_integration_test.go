//go:build integration

package main

import (
	"context"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

func TestWallFreeXReadOnlyIntegration(t *testing.T) {
	bothNetworks(t, func(t *testing.T, r readOnlyRPC) {
		sw := swappi.NewClient(r)
		if err := sw.Refresh(t.Context(), r.id); err != nil {
			t.Fatal(err)
		}
		cfg, err := loadConfig()
		if err != nil {
			t.Fatal(err)
		}
		wall := wallfreex.NewClient(r, nil, cfg.WallFreeXQuoteURL)
		if err := wall.Verify(t.Context(), r.id); err != nil {
			t.Fatal(err)
		}
		session, _, closeSession := servicesMCPClient(t, newHandlerWithServices(nil, nil, nil, service.NewSwapService(sw, wall, r), nil))
		defer closeSession()
		stable, other := swapUSDT, mainUSDT0
		if r.id == 71 {
			stable, other = testUSDT, testETH
		}
		for _, pair := range []struct{ name, in, out, amount string }{
			{"CFX_to_token", "CFX", stable, "1000000000000000000"},
			{"token_to_CFX", stable, "CFX", "10000000000000000"},
			{"token_to_token", stable, other, "10000000000000000"},
		} {
			t.Run(pair.name, func(t *testing.T) {
				amount := pair.amount
				if r.id == 71 && pair.in == "CFX" {
					amount = "10000000000000000000"
				}
				for _, field := range []string{"amountIn", "amountOut"} {
					if field == "amountOut" && r.id == 71 && pair.in == "CFX" {
						amount = "1000000000000000000"
					}
					args := map[string]any{"chainId": r.id, "dex": "wallfreex", "tokenIn": pair.in, "tokenOut": pair.out, field: amount}
					list := liveTool[service.SwapQuotes](t, session, "quote_swap", args)
					if list.ChainID != r.id || len(list.Quotes) != 1 || list.Quotes[0].Quote.DEX != "wallfreex" {
						t.Fatal(list)
					}
					offer := list.Quotes[0]
					if offer.Quote.TokenIn != pair.in || offer.Quote.TokenOut != pair.out || field == "amountIn" && offer.Quote.AmountIn != amount || field == "amountOut" && offer.Quote.AmountOut != amount {
						t.Fatal(offer)
					}
					r.checkWallFreeX(t, offer)
					if pair.in == "CFX" || pair.out == "CFX" {
						p := liveTool[service.SwapPreparation](t, session, "prepare_swap", map[string]any{"chainId": r.id, "from": publicOwner, "quote": offer.Quote, "slippageBps": 50})
						if p.Status == "quote_updated" {
							if p.WalletRequest != nil || p.Quote.QuotedAmount == offer.Quote.QuotedAmount {
								t.Fatal(p)
							}
							r.checkWallFreeX(t, p.SwapOffer)
						} else if p.Status == "approval_required" {
							d, _ := wallfreex.DeploymentFor(r.id)
							if pair.in == "CFX" || p.ApprovalArgs == nil || p.WalletRequest != nil || p.ApprovalArgs.Spender != d.Router.Hex() || p.ApprovalArgs.Amount != p.RequiredAllowance {
								t.Fatal(p)
							}
							t.Logf("approval block=%s spender=%s current=%s required=%s", p.BlockNumber, p.ApprovalArgs.Spender, p.CurrentAllowance, p.RequiredAllowance)
						} else {
							d, _ := wallfreex.DeploymentFor(r.id)
							if p.Status != "ready" || p.WalletRequest == nil || p.WalletRequest.Params[0].To != d.Router.Hex() || p.FeeEstimate == nil {
								t.Fatal(p)
							}
							t.Logf("preview block=%s router=%s max=%s min=%s value=%s gas=%s", p.BlockNumber, d.Router, p.AmountInMax, p.AmountOutMin, p.WalletRequest.Params[0].Value, p.FeeEstimate.Gas)
						}
					}
					if pair.in == "CFX" {
						args["dex"] = "all"
						both := liveTool[service.SwapQuotes](t, session, "quote_swap", args)
						if len(both.Quotes) != 2 || both.Quotes[0].BlockHash != both.Quotes[1].BlockHash || both.Quotes[0].Quote.DEX == both.Quotes[1].Quote.DEX {
							t.Fatal(both)
						}
						cmp := units(t, both.Quotes[0].Quote.QuotedAmount).Cmp(units(t, both.Quotes[1].Quote.QuotedAmount))
						if field == "amountIn" && cmp < 0 || field == "amountOut" && cmp > 0 {
							t.Fatal(both)
						}
						for _, q := range both.Quotes {
							if q.Quote.DEX == "swappi" {
								r.checkRouter(t, q)
							} else {
								r.checkWallFreeX(t, q)
							}
						}
					}
					amount = offer.Quote.QuotedAmount
				}
			})
		}
		t.Run("simulated_429_live_RPC", func(t *testing.T) {
			bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(429) }))
			defer bad.Close()
			local := wallfreex.NewClient(r, bad.Client(), bad.URL)
			if err := local.Verify(t.Context(), r.id); err != nil {
				t.Fatal(err)
			}
			session, _, closeSession := servicesMCPClient(t, newHandlerWithServices(nil, nil, nil, service.NewSwapService(sw, local, r), nil))
			defer closeSession()
			for _, field := range []string{"amountIn", "amountOut"} {
				list := liveTool[service.SwapQuotes](t, session, "quote_swap", map[string]any{"chainId": r.id, "dex": "wallfreex", "tokenIn": "CFX", "tokenOut": stable, field: "10000000000000000"})
				offer := list.Quotes[0]
				if len(offer.Routes) != 1 || !slices.ContainsFunc(offer.Warnings, func(w service.SwapWarning) bool { return w.Type == "route_fallback" }) {
					t.Fatal(offer)
				}
				r.checkWallFreeX(t, offer)
			}
		})
	})
}

// Independently verify each hop with the single-pool Quoter methods. Production
// uses packed paths and Multicall3. Never submit a wallet request.
func (r readOnlyRPC) checkWallFreeX(t *testing.T, offer service.SwapOffer) {
	t.Helper()
	d, _ := wallfreex.DeploymentFor(r.id)
	q := offer.Quote
	exactIn := q.AmountIn != ""
	block := rpc.BlockNumberOrHashWithHash(common.HexToHash(offer.BlockHash), true)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	call := func(target common.Address, name string, types []string, args ...any) []byte {
		method := abi.NewMethod(name, name, abi.Function, "view", true, false, abiArgs(t, types...), nil)
		data, err := method.Inputs.Pack(args...)
		if err != nil {
			t.Fatal(err)
		}
		var raw hexutil.Bytes
		if err := r.Call(ctx, r.id, "eth_call", &raw, map[string]string{"to": target.Hex(), "data": hexutil.Encode(append(method.ID, data...))}, block); err != nil {
			t.Fatalf("independent %s at %s failed (%T)", name, offer.BlockHash, err)
		}
		return raw
	}
	in, out := new(big.Int), new(big.Int)
	expected := new(big.Rat)
	for _, route := range offer.Routes {
		if len(route.Fees)+1 != len(route.Path) || len(route.Pools) != len(route.Fees) || len(route.Fees) == 0 {
			t.Fatal(route)
		}
		input, output := units(t, route.AmountIn), units(t, route.AmountOut)
		in.Add(in, input)
		out.Add(out, output)
		name, amount, want := "quoteExactInputSingle", input, output
		if !exactIn {
			name, amount, want = "quoteExactOutputSingle", output, input
		}
		rate := big.NewRat(1, 1)
		for j := range route.Fees {
			i := j
			if !exactIn {
				i = len(route.Fees) - 1 - j
			}
			a, b := common.HexToAddress(route.Path[i]), common.HexToAddress(route.Path[i+1])
			fee := big.NewInt(int64(route.Fees[i]))
			pool := call(d.Factory, "getPool", []string{"address", "address", "uint24"}, a, b, fee)
			if len(pool) != 32 || common.BytesToAddress(pool) != common.HexToAddress(route.Pools[i]) {
				t.Fatal(route)
			}
			slot := call(common.BytesToAddress(pool), "slot0", nil)
			if len(slot) != 224 || new(big.Int).SetBytes(slot[:32]).Sign() == 0 {
				t.Fatal("invalid pool price")
			}
			sqrt := new(big.Int).SetBytes(slot[:32])
			ratio := new(big.Rat).SetFrac(sqrt, new(big.Int).Lsh(big.NewInt(1), 96))
			if a.Cmp(b) > 0 {
				ratio.Inv(ratio)
			}
			rate.Mul(rate, ratio.Mul(ratio, ratio))
			raw := call(d.Quoter, name, []string{"address", "address", "uint24", "uint256", "uint160"}, a, b, fee, amount, new(big.Int))
			if len(raw) != 32 {
				t.Fatal("invalid single-hop quote")
			}
			amount = new(big.Int).SetBytes(raw)
		}
		theory := rate.Mul(rate, new(big.Rat).SetInt(input))
		expected.Add(expected, theory)
		if route.PriceImpactPercent != liveImpact(output, theory) {
			t.Fatal("route price impact mismatch", route)
		}
		if amount.Cmp(want) != 0 {
			t.Fatal(amount, want)
		}
	}
	if expected.Sign() <= 0 || offer.PriceImpactPercent != liveImpact(out, expected) {
		t.Fatal("total price impact mismatch", offer)
	}
	if q.ChainID != r.id || q.DEX != "wallfreex" || exactIn && (in.String() != q.AmountIn || out.String() != q.QuotedAmount) || !exactIn && (in.String() != q.QuotedAmount || out.String() != q.AmountOut) {
		t.Fatal(offer)
	}
	fallback := slices.ContainsFunc(offer.Warnings, func(w service.SwapWarning) bool { return w.Type == "route_fallback" })
	t.Logf("chain=%d block=%s hash=%s exactIn=%t in=%s out=%s routes=%d fallback=%t", r.id, offer.BlockNumber, offer.BlockHash, exactIn, in, out, len(offer.Routes), fallback)
}

func liveImpact(out *big.Int, theory *big.Rat) string {
	loss := new(big.Rat).Sub(theory, new(big.Rat).SetInt(out))
	return loss.Mul(loss, big.NewRat(100, 1)).Quo(loss, theory).FloatString(4)
}
