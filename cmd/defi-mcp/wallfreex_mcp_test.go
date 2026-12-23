package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/v3test"
)

func TestWallFreeXMCP(t *testing.T) {
	for _, fault := range []string{"", "swappi", "wallfreex", "both", "fallback", "single"} {
		t.Run(fault, func(t *testing.T) {
			r := newMCPSwapRPC(t)
			v := v3test.New(t, 1030, common.HexToHash("0x10"), r)
			v.In, v.Out = common.HexToAddress(swapUSDT), v.D.WCFX
			var hits atomic.Int32
			var fallback atomic.Bool
			fallback.Store(fault == "fallback")
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				hits.Add(1)
				if fallback.Load() {
					w.WriteHeader(429)
					return
				}
				fmt.Fprint(w, v.Candidate(fault != "single"))
			}))
			defer srv.Close()
			sw, wall := swappi.NewClient(r), wallfreex.NewClient(v, nil, srv.URL)
			if err := sw.Refresh(t.Context(), 1030); err != nil {
				t.Fatal(err)
			}
			if err := wall.Verify(t.Context(), 1030); err != nil {
				t.Fatal(err)
			}
			if fault == "swappi" || fault == "both" {
				r.fault = "quote"
			}
			if fault == "wallfreex" || fault == "both" {
				v.Fault = "batch"
			}
			session, ctx, cleanup := servicesMCPClient(t, newHandlerWithServices(nil, nil, service.NewApprovalService(r), service.NewSwapService(sw, wall, r), nil))
			defer cleanup()
			args := swapQuoteArgs()
			args["dex"] = "all"
			if fault == "both" {
				for _, hint := range []string{"swappi:", "wallfreex:"} {
					checkMCPError(t, ctx, session, "quote_swap", args, hint)
				}
				return
			}
			result := callMCPTool(t, ctx, session, "quote_swap", args)
			if result["bestDex"] != nil || result["comparison"] != nil || hits.Load() != 1 {
				t.Fatal(result)
			}
			offers := result["quotes"].([]any)
			if fault == "swappi" || fault == "wallfreex" {
				singleOffer(t, result)
				failures := result["failures"].([]any)
				if len(failures) != 1 || failures[0].(map[string]any)["dex"] != fault || strings.Contains(fmt.Sprint(failures), "sensitive") {
					t.Fatal(result)
				}
			} else if len(offers) != 2 || result["failures"] != nil {
				t.Fatal(result)
			}
			for i, raw := range offers {
				offer := raw.(map[string]any)
				q := offer["quote"].(map[string]any)
				isWall := q["dex"] == "wallfreex"
				expected := r.d.Router
				if isWall {
					expected = v.D.Router
					if (fault == "fallback") != strings.Contains(fmt.Sprint(offer["warnings"]), "route_fallback") {
						t.Fatal(offer)
					}
					if fault == "" && (i != 1 || len(offer["routes"].([]any)) != 2) {
						t.Fatal(result)
					}
				}
				count := hits.Load()
				prep := map[string]any{"chainId": 1030, "quote": q, "from": swapOwner, "slippageBps": 50}
				// Only the other exchange has been approved.
				other := v.D.Router
				if isWall {
					other = r.d.Router
				}
				r.approvedSpender.Store(&other)
				needs := callMCPTool(t, ctx, session, "prepare_swap", prep)
				if needs["status"] != "approval_required" || needs["walletRequest"] != nil || needs["approvalArgs"].(map[string]any)["spender"] != expected.Hex() || (hits.Load() != count) != isWall {
					t.Fatal(needs)
				}
				if !isWall {
					continue
				}
				approval := callMCPTool(t, ctx, session, "prepare_erc20_approval", needs["approvalArgs"])
				if approval["spender"] != expected.Hex() {
					t.Fatal(approval)
				}
				r.approvedSpender.Store(&expected)
				checkWallResult(t, callMCPTool(t, ctx, session, "prepare_swap", prep))
				fallback.Store(true)
				ready := callMCPTool(t, ctx, session, "prepare_swap", prep)
				if fault != "single" && fault != "fallback" {
					if ready["status"] != "quote_updated" || ready["walletRequest"] != nil {
						t.Fatal(ready)
					}
					prep["quote"] = ready["quote"]
					ready = callMCPTool(t, ctx, session, "prepare_swap", prep)
				}
				if ready["status"] != "ready" || !strings.Contains(fmt.Sprint(ready["warnings"]), "route_fallback") {
					t.Fatal(ready)
				}
				checkWallResult(t, ready)
				tx := ready["walletRequest"].(map[string]any)["params"].([]any)[0].(map[string]any)
				if tx["to"] != expected.Hex() || !strings.HasPrefix(tx["data"].(string), "0xac9650d8") {
					t.Fatal(tx)
				}
			}
		})
	}
}
func TestWallFreeXUnlistedRiskAndSelectedApproval(t *testing.T) {
	r := newMCPSwapRPC(t)
	v := v3test.New(t, 1030, common.HexToHash("0x10"), r)
	v.In, v.Out = common.HexToAddress("0x5678"), v.D.WCFX
	v.Loss = [2]int64{101, 61}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, v.Candidate(true)) }))
	defer server.Close()
	wall := wallfreex.NewClient(v, nil, server.URL)
	if err := wall.Verify(t.Context(), 1030); err != nil {
		t.Fatal(err)
	}
	sw := swappi.NewClient(r)
	if err := sw.Refresh(t.Context(), 1030); err != nil {
		t.Fatal(err)
	}
	session, ctx, cleanup := servicesMCPClient(t, newHandlerWithServices(nil, nil, nil, service.NewSwapService(sw, wall, r), nil))
	defer cleanup()
	checkWarnings := func(item map[string]any) {
		t.Helper()
		text := fmt.Sprint(item["warnings"])
		if !strings.Contains(text, "unlisted_token") || !strings.Contains(text, v.In.Hex()) || !strings.Contains(text, "high_price_impact") || strings.Count(text, "high_route_price_impact") != 2 {
			t.Fatal(item)
		}
	}
	args := swapQuoteArgs()
	args["tokenIn"] = v.In.Hex()
	for _, dex := range []string{"wallfreex", "all"} {
		args["dex"] = dex
		offer := singleOffer(t, callMCPTool(t, ctx, session, "quote_swap", args))
		checkWarnings(offer)
		q := offer["quote"].(map[string]any)
		q["quotedAmount"] = "839"
		prep := map[string]any{"chainId": 1030, "from": swapOwner, "quote": q, "slippageBps": 50}
		update := callMCPTool(t, ctx, session, "prepare_swap", prep)
		if update["status"] != "quote_updated" || update["walletRequest"] != nil {
			t.Fatal(update)
		}
		checkWarnings(update)
		prep["quote"] = update["quote"]
		r.approved.Store(true)
		ready := callMCPTool(t, ctx, session, "prepare_swap", prep)
		if ready["status"] != "ready" || ready["walletRequest"] == nil {
			t.Fatal(ready)
		}
		checkWarnings(ready)
	}
}
func checkWallResult(t *testing.T, result map[string]any) {
	t.Helper()
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var p service.SwapPreparation
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	checkWallPreview(t, p)
}

// Decode the wire data from prepare_swap, independently of the production ABI.
func checkWallPreview(t *testing.T, p service.SwapPreparation) {
	t.Helper()
	d, err := wallfreex.DeploymentFor(p.ChainID)
	if err != nil || p.Status != "ready" || p.Quote.DEX != "wallfreex" || p.WalletRequest == nil || len(p.WalletRequest.Params) != 1 || p.Deadline != p.QuotedAt+1800 || p.FeeEstimate == nil {
		t.Fatal(p)
	}
	tx := p.WalletRequest.Params[0]
	data := hexutil.MustDecode(tx.Data)
	if tx.To != d.Router.Hex() || tx.From != p.From || len(data) < 4 || hexutil.Encode(data[:4]) != "0xac9650d8" {
		t.Fatal(tx)
	}
	typ, err := abi.NewType("bytes[]", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	args, err := (abi.Arguments{{Type: typ}}).Unpack(data[4:])
	if err != nil {
		t.Fatal(err)
	}
	calls := args[0].([][]byte)
	exactIn, nativeIn, nativeOut := p.Quote.AmountIn != "", p.Quote.TokenIn == "CFX", p.Quote.TokenOut == "CFX"
	expected := len(p.Routes)
	if nativeIn || nativeOut {
		expected++
	}
	if len(calls) != expected || len(p.Routes) == 0 {
		t.Fatal(len(calls), expected)
	}
	recipient := common.HexToAddress(p.From)
	if nativeOut {
		recipient = d.Router
	}
	total, paid, received := new(big.Int), new(big.Int), new(big.Int)
	amount := func(value string) *big.Int {
		n, ok := new(big.Int).SetString(value, 10)
		if !ok || n.Sign() <= 0 {
			t.Fatal(value)
		}
		return n
	}
	for i, route := range p.Routes {
		input, output := amount(route.AmountIn), amount(route.AmountOut)
		paid.Add(paid, input)
		received.Add(received, output)
		fixed, quoted, selector := input, output, "0xc04b8d59"
		if !exactIn {
			fixed, quoted, selector = output, input, "0xf28c0498"
		}
		delta := new(big.Int).Mul(quoted, big.NewInt(int64(p.SlippageBps)))
		delta.Quo(delta, big.NewInt(10000))
		limit := new(big.Int).Add(quoted, delta)
		if exactIn {
			limit.Sub(quoted, delta)
		}
		total.Add(total, limit)
		if len(route.Path) != len(route.Fees)+1 {
			t.Fatal(route)
		}
		path := common.HexToAddress(route.Path[0]).Bytes()
		for j, f := range route.Fees {
			next := common.HexToAddress(route.Path[j+1]).Bytes()
			fee := common.FromHex(fmt.Sprintf("%06x", f))
			if exactIn {
				path = append(append(path, fee...), next...)
			} else {
				path = append(append(next, fee...), path...)
			}
		}
		b := calls[i]
		word := func(k int) *big.Int { return new(big.Int).SetBytes(b[4+32*k : 36+32*k]) }
		if len(b) < 228+len(path) || hexutil.Encode(b[:4]) != selector || word(0).Int64() != 32 || word(1).Int64() != 160 || word(2).Cmp(recipient.Big()) != 0 || word(3).Uint64() != p.Deadline || word(4).Cmp(fixed) != 0 || word(5).Cmp(limit) != 0 || word(6).Int64() != int64(len(path)) || !bytes.Equal(b[228:228+len(path)], path) {
			t.Fatalf("route %d differs from wallet request %x", i, b)
		}
	}
	if p.AmountIn != paid.String() || p.AmountOut != received.String() || exactIn && p.AmountOutMin != total.String() || !exactIn && p.AmountInMax != total.String() {
		t.Fatal(p)
	}
	payment, minimum := paid, total
	if !exactIn {
		payment, minimum = total, received
	}
	if nativeIn {
		if tx.Value != hexutil.EncodeBig(payment) || hexutil.Encode(calls[len(calls)-1]) != "0x12210e8a" {
			t.Fatal("invalid CFX value or refund")
		}
	} else if tx.Value != "" || p.RequiredAllowance != payment.String() {
		t.Fatal("invalid token payment")
	}
	if nativeOut {
		last := calls[len(calls)-1]
		if len(last) != 68 || hexutil.Encode(last[:4]) != "0x49404b7c" || new(big.Int).SetBytes(last[4:36]).Cmp(minimum) != 0 || common.BytesToAddress(last[36:]) != common.HexToAddress(p.From) {
			t.Fatal("invalid unwrap")
		}
	}
}
func TestWallFreeXPreviewMatrix(t *testing.T) {
	for _, pair := range []struct{ in, out string }{{"CFX", swapUSDT}, {swapUSDT, "CFX"}, {swapUSDT, "0x1111111111111111111111111111111111111111"}} {
		t.Run(pair.in+"-"+pair.out, func(t *testing.T) {
			r := newMCPSwapRPC(t)
			r.funds = 2000
			v := v3test.New(t, 1030, common.HexToHash("0x10"), r)
			r.approvedSpender.Store(&v.D.Router)
			asset := func(token string) common.Address {
				if token == "CFX" {
					return v.D.WCFX
				}
				return common.HexToAddress(token)
			}
			v.In, v.Out = asset(pair.in), asset(pair.out)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, v.Candidate(true)) }))
			defer srv.Close()
			wall := wallfreex.NewClient(v, nil, srv.URL)
			if err := wall.Verify(t.Context(), 1030); err != nil {
				t.Fatal(err)
			}
			session, ctx, closeSession := servicesMCPClient(t, newHandlerWithServices(nil, nil, nil, service.NewSwapService(nil, wall, r), nil))
			defer closeSession()
			for _, field := range []string{"amountIn", "amountOut"} {
				offer := singleOffer(t, callMCPTool(t, ctx, session, "quote_swap", map[string]any{
					"dex": "wallfreex", "chainId": 1030, "tokenIn": pair.in, "tokenOut": pair.out, field: "1000",
				}))
				result := callMCPTool(t, ctx, session, "prepare_swap", map[string]any{"chainId": 1030, "quote": offer["quote"], "from": swapOwner, "slippageBps": 50})
				if len(result["routes"].([]any)) != 2 {
					t.Fatal(result)
				}
				checkWallResult(t, result)
			}
		})
	}
}
