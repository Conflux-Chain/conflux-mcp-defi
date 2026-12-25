package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/postest"
)

// Fixtures are keyed by the target and full calldata inside aggregate3.
func coreReply(t *testing.T, id int, tx map[string]string, samples map[string]map[string]string, share int64) string {
	t.Helper()
	calls, err := postest.CoreCalls(id, tx)
	if err != nil {
		t.Error(err)
		return "0x"
	}
	results := make([]rpc.Result3, len(calls))
	for i, c := range calls {
		value, ok := samples[hexutil.Encode(c.Target[:])][hexutil.Encode(c.CallData)]
		if value == "dynamic" {
			value = fmt.Sprintf("0x%064x", share)
		}
		results[i] = rpc.Result3{Success: ok, ReturnData: common.FromHex(value)}
	}
	raw, err := postest.PackResults(results)
	if err != nil {
		t.Error(err)
	}
	return hexutil.Encode(raw)
}

func feeEndpoint(t *testing.T, chain string, calls map[string]map[string]string, share *atomic.Int64) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		var res any
		switch req.Method {
		case "cfx_getStatus":
			res = map[string]string{"chainId": chain}
		case "cfx_epochNumber":
			if len(req.Params) != 1 || string(req.Params[0]) != `"latest_state"` {
				t.Error("expected executed epoch")
			}
			res = "0x123"
		case "cfx_call":
			var tx map[string]string
			if len(req.Params) != 2 || string(req.Params[1]) != `"0x123"` || json.Unmarshal(req.Params[0], &tx) != nil || len(tx) != 2 {
				t.Error("unexpected Core call or epoch")
				return
			}
			id := 1030
			if chain == "0x1" {
				id = 71
			}
			res = coreReply(t, id, tx, calls, share.Load())
		default:
			t.Error("unexpected Core request", req.Method)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
	}))
	t.Cleanup(server.Close)
	return server.URL
}

const nuc = "0x8098ad6ca907cee2cd64ecfc90f30a8e21311c87"
const shui = "0x80d78c94e2502cc199cec9614272bf8541de4cf7"
const test5 = "0x8f3e66b315ab19bec217fb94e0c578eddf0abf0a"

func poolFeeSamples() (mainCalls, testCalls map[string]map[string]string) {
	addr := func(s string) string { return common.HexToHash(s).Hex() }
	word := func(n int) string { return fmt.Sprintf("0x%064x", n) }
	mainCalls = map[string]map[string]string{
		nuc: {
			"0x3e7321b5": addr("0x808f81acc4618a05c8253a7b41240468c08cd64c"),
			"0x231da72f": addr("0x889138644274a7dc602f25a7e7d53ff40e6d0091"),
			"0x5c4150c7": addr("0x374122b3c179586c704e666f11a0001ea42f33cb"),
			"0xf586c6d9": word(32) + word(1)[2:] + addr("0x8515d9c04967eac70db5ff8043293d3a13fc5b2e")[2:],
			"0x67a1aa4f": "dynamic",
		},
		shui: {
			"0x840d89ec": addr("0x1858a8d367e69cd9e23d0da4169885a47f05f1be"),
			"0xf4876501": addr("0x8d231f47db216d55bfa1bccb6402716f6715b1d4"),
			"0xc11a5630": word(1_000_000_000), "0xeaf4ccdc": word(100_000_000),
		},
		"0x8d231f47db216d55bfa1bccb6402716f6715b1d4": {
			"0xbd0b2dad" + addr("0x80d78c94e2502cc199cec9614272bf8541de4cf7")[2:]: "dynamic",
		},
	}
	testCalls = map[string]map[string]string{
		test5: {"0x47608ec7": addr("0x102e78b92be30e94203adf676f50563cbe3a5525"), "0x1755ff21": addr("0x8979d09b0bf7c1e9cb291d496110619ff893240c")},
		"0x8424c5736f99dcfe7deb1aa250b232eccf59610f": {
			"0x47608ec7": addr("0x1e91e86c7f48ddab885d0f21b2f83965a549e233"), "0x1755ff21": addr("0x8a2321ac3e04a707e7f87e820c2bca6a0ff76435"),
		},
		"0x8979d09b0bf7c1e9cb291d496110619ff893240c": {
			"0xbd0b2dad" + addr("0x8f3e66b315ab19bec217fb94e0c578eddf0abf0a")[2:]: "dynamic",
		},
		"0x8a2321ac3e04a707e7f87e820c2bca6a0ff76435": {
			"0xbd0b2dad" + addr("0x8424c5736f99dcfe7deb1aa250b232eccf59610f")[2:]: word(9000),
		},
	}
	return mainCalls, testCalls
}

func TestPoolFeesOverMCP(t *testing.T) {
	addr := func(s string) string { return common.HexToHash(s).Hex() }
	word := func(n int) string { return fmt.Sprintf("0x%064x", n) }
	for _, fault := range []string{"dynamic", "wrongBridge", "extraPool", "badOffset", "zeroLocalShare", "wrongChain", "wrongTarget", "badBase", "badFee", "zeroBridgeFee", "missing", "empty"} {
		t.Run(fault, func(t *testing.T) {
			var share atomic.Int64
			mainCalls, testCalls := poolFeeSamples()
			chain := "0x1"
			mainFees := map[string]any{"Nucleon": "10", "SHUI": "19", "PHX V1": nil}
			testFees := map[string]any{"e-test5": "10", "e-test6": "10"}
			switch fault {
			case "wrongBridge":
				mainFees["Nucleon"] = nil
			case "extraPool":
				mainCalls[nuc]["0xf586c6d9"] = word(32) + word(2)[2:] + addr("0x8515d9c04967eac70db5ff8043293d3a13fc5b2e")[2:] + word(1)[2:]
				mainFees["Nucleon"] = nil
			case "badOffset":
				mainCalls[nuc]["0xf586c6d9"] = word(64) + mainCalls[nuc]["0xf586c6d9"][66:]
				mainFees["Nucleon"] = nil
			case "zeroBridgeFee":
				mainCalls[shui]["0xeaf4ccdc"] = word(0)
				mainFees["SHUI"] = "10"
			case "wrongChain":
				chain = "0x405"
				testFees["e-test5"], testFees["e-test6"] = nil, nil
			case "wrongTarget":
				testCalls[test5]["0x1755ff21"] = word(1)
				testFees["e-test5"] = nil
			case "badBase":
				mainCalls[shui]["0xc11a5630"] = word(0)
				mainFees["SHUI"] = nil
			case "badFee":
				mainCalls[shui]["0xeaf4ccdc"] = word(1_000_000_001)
				mainFees["SHUI"] = nil
			case "missing":
				delete(mainCalls[shui], "0xeaf4ccdc")
				mainFees["SHUI"] = nil
			case "empty", "zeroLocalShare":
				testFees["e-test5"] = nil
			}
			mainURL := feeEndpoint(t, "0x405", mainCalls, &share)
			testURL := feeEndpoint(t, chain, testCalls, &share)
			core, err := pospool.NewCoreClient(mainURL, testURL)
			if err != nil {
				t.Fatal(err)
			}
			defer core.Close()
			es := &postest.RPC{Fault: fault}
			session, ctx, closeSession := servicesMCPClient(t, newHandlerWithPoS(nil, nil, nil, nil, nil, service.NewPoSService(es, core)))
			defer closeSession()
			check := func(id int, want map[string]any) {
				t.Helper()
				list := callMCPTool(t, ctx, session, "list_pos_pools", map[string]int{"chainId": id})
				for _, raw := range list["pools"].([]any) {
					p := raw.(map[string]any)
					name := p["name"].(string)
					if expected, ok := want[name]; ok {
						if value, exists := p["serviceFeePercent"]; !exists || value != expected {
							t.Errorf("%s fee=%v want %v", name, value, expected)
						}
						delete(want, name)
					}
					annual, exists := p["annualizedRate"].(map[string]any)["percent"]
					if !exists || ((name == "Nucleon" || name == "SHUI") && annual != nil) || (id == 71 && annual != "7.34") {
						t.Errorf("%s unexpected annualized rate %v", name, annual)
					}
				}
				if len(want) != 0 {
					t.Fatal("missing pools", want)
				}
			}
			share.Store(9000)
			check(1030, mainFees)
			check(71, testFees)
			if fault == "dynamic" {
				share.Store(0)
				check(1030, map[string]any{"Nucleon": nil, "SHUI": nil})
				check(71, map[string]any{"e-test5": nil, "e-test6": "10"})
				share.Store(1)
				check(1030, map[string]any{"Nucleon": "99.99", "SHUI": "99.991"})
				check(71, map[string]any{"e-test5": "99.99", "e-test6": "10"})
				share.Store(9123)
				check(1030, map[string]any{"Nucleon": "8.77", "SHUI": "17.893"})
				check(71, map[string]any{"e-test5": "8.77", "e-test6": "10"})
				share.Store(10000)
				check(1030, map[string]any{"Nucleon": "0", "SHUI": "10"})
				check(71, map[string]any{"e-test5": "0", "e-test6": "10"})
				share.Store(10001)
				check(1030, map[string]any{"Nucleon": nil, "SHUI": nil})
				check(71, map[string]any{"e-test5": nil, "e-test6": "10"})
			}
		})
	}
}
