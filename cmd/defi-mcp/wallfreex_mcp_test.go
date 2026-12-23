package main

import (
	"fmt"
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
				r.approved.Store(false)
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
				r.approved.Store(true)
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
