package pospool

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/postest"
)

func TestCoreMulticall(t *testing.T) {
	pools, _ := Pools(1030)
	abc, phx := pools[1], pools[2]
	for _, mode := range []string{"ok", "wrongChain", "zeroEpoch", "mismatch", "revertAPR", "badShare", "missingResult", "trailingData", "timeout", "429"} {
		t.Run(mode, func(t *testing.T) {
			var batches atomic.Int32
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
					id := "0x405"
					if mode == "wrongChain" {
						id = "0x1"
					}
					res = map[string]string{"chainId": id}
				case "cfx_epochNumber":
					if mode == "wrongChain" || len(req.Params) != 1 || string(req.Params[0]) != `"latest_state"` {
						t.Error("unexpected epoch request")
					}
					res = "0x7"
					if mode == "zeroEpoch" {
						res = "0x0"
					}
				case "cfx_call":
					var msg map[string]string
					if batches.Add(1) != 1 || len(req.Params) != 2 || string(req.Params[1]) != `"0x7"` || json.Unmarshal(req.Params[0], &msg) != nil {
						t.Error("expected one call at the verified epoch")
						return
					}
					calls, err := postest.CoreCalls(1030, msg)
					if err != nil || len(calls) != 9 {
						t.Errorf("expected 9 subcalls, got %d (%v)", len(calls), err)
						return
					}
					switch mode {
					case "timeout":
						<-r.Context().Done()
						return
					case "429":
						w.WriteHeader(http.StatusTooManyRequests)
						return
					}
					results := make([]rpc.Result3, len(calls))
					for i, c := range calls {
						results[i] = coreSample(t, c, mode)
					}
					if mode == "missingResult" {
						results = results[:len(results)-1]
					}
					raw, err := postest.PackResults(results)
					if err != nil {
						t.Error(err)
					}
					if mode == "trailingData" {
						raw = append(raw, 0)
					}
					res = hexutil.Encode(raw)
				default:
					t.Error(req.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
			}))
			defer server.Close()
			client, err := NewCoreClient(server.URL, server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			timeout := 2 * time.Second
			if mode == "timeout" {
				timeout = 500 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			// Reorder the pools and include a different network and an unverified bridge.
			testnet, _ := Pools(71)
			got := client.Rates(ctx, 1030, []Pool{phx, testnet[0], pools[0], abc})
			if mode == "wrongChain" || mode == "zeroEpoch" {
				if batches.Load() != 0 || len(got) != 0 {
					t.Fatal("unverified snapshot reached Multicall3")
				}
				return
			}
			if batches.Load() != 1 {
				t.Fatal("batch count", batches.Load())
			}
			switch mode {
			case "timeout", "429", "missingResult", "trailingData":
				if len(got) != 0 || (mode == "timeout" && ctx.Err() != context.DeadlineExceeded) {
					t.Fatal(got, ctx.Err())
				}
				return
			}
			if len(got) != 2 || fmt.Sprint(got[abc.Address].Share) != "9200" {
				t.Fatal("unrelated ABC rate lost or unexpected pool included", got)
			}
			r := got[phx.Address]
			if mode == "mismatch" {
				if r != (CoreRate{}) {
					t.Fatal("unverified bridge", r)
				}
				return
			}
			share, hourly := "10000", "10123"
			if mode == "revertAPR" {
				hourly = "<nil>"
			}
			if mode == "badShare" {
				share = "<nil>"
			}
			if fmt.Sprint(r.BridgeShare) != "900000000" || fmt.Sprint(r.Share) != share || fmt.Sprint(r.Hourly) != hourly {
				t.Fatal(r)
			}
		})
	}
}

func coreSample(t *testing.T, c rpc.Call3, mode string) rpc.Result3 {
	t.Helper()
	var value []byte
	switch hexutil.Encode(c.CallData) {
	case "0x47608ec7":
		value = common.FromHex(abcPool)
	case "0x1755ff21":
		value = common.FromHex("0x84c9fe134d33f61ae7a823ddf623223fb95d2113")
	case "0xbd0b2dad0000000000000000000000008dc66bb7363c4cbda31d82e5c9a8e92970933c26":
		value = number(9200)
	case "0xe6a3665f":
		value = common.FromHex(phxV2Pool)
	case "0xf4876501":
		value = common.FromHex("0x868bd2edb59558c25f77b376a2efd814e7e356da")
		if mode == "mismatch" {
			value = number(1)
		}
	case "0xc11a5630":
		value = number(1_000_000_000)
	case "0xeaf4ccdc":
		value = number(100_000_000)
	case "0x61a72da7":
		return rpc.Result3{Success: mode != "revertAPR", ReturnData: number(10123)}
	case "0xbd0b2dad00000000000000000000000085563039ad8725c6e812b750d666fab95bb50a81":
		value = number(10000)
		if mode == "badShare" {
			return rpc.Result3{Success: true, ReturnData: value[1:]}
		}
	default:
		t.Error("unexpected call", c)
	}
	return rpc.Result3{Success: true, ReturnData: common.LeftPadBytes(value, 32)}
}
