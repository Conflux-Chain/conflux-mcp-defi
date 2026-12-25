package pospool

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

func TestCoreIndependentIndicators(t *testing.T) {
	p, _ := Pools(1030)
	target := p[2].Address
	br := bridges[target]
	for _, blocked := range []string{"poolAPR()", "_userShareRatio(address)"} {
		t.Run(blocked, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					ID     int
					Method string
					Params []json.RawMessage
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Method != "cfx_call" {
					t.Error("expected cfx_call")
					return
				}
				var tx map[string]string
				if err := json.Unmarshal(req.Params[0], &tx); err != nil {
					t.Error(err)
					return
				}
				sel := tx["data"][:10]
				if sel == hexutil.Encode(callData(blocked)) {
					<-r.Context().Done()
					return
				}
				vals := map[string][]byte{
					"eSpacePoolAddr()": target.Bytes(), "posPoolAddr()": br.pool.Bytes(), "RATIO_BASE()": number(1_000_000_000),
					"_userShareRatio(address)": number(10000), "poolAPR()": number(10123), "poolShareRatio()": number(100_000_000),
				}
				for sig, value := range vals {
					if sel == hexutil.Encode(callData(sig)) {
						w.Header().Set("Content-Type", "application/json")
						_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": common.BytesToHash(value).Hex()})
						return
					}
				}
				t.Error("unexpected selector", sel)
			}))
			defer server.Close()
			c, err := NewCoreClient(server.URL, server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			got := (coreSnapshot{rpc: c.mainnet, epoch: 7}).readBridge(ctx, p[2], br)
			if fmt.Sprint(got.BridgeShare) != "900000000" || (blocked == "poolAPR()" && (got.Hourly != nil || fmt.Sprint(got.Share) != "10000")) ||
				(blocked == "_userShareRatio(address)" && (got.Share != nil || fmt.Sprint(got.Hourly) != "10123")) {
				t.Fatal(got)
			}
		})
	}
}

func TestCoreBridgeAssociation(t *testing.T) {
	for _, mode := range []string{"ok", "chain", "mismatch", "partial", "slowSHUI"} {
		t.Run(mode, func(t *testing.T) {
			pools, _ := Pools(1030)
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
					if mode == "chain" {
						id = "0x1"
					}
					res = map[string]string{"chainId": id}
				case "cfx_epochNumber":
					res = "0x7"
				case "cfx_call":
					if mode == "chain" || string(req.Params[1]) != `"0x7"` {
						t.Error("wrong chain/epoch")
					}
					var tx map[string]string
					if err := json.Unmarshal(req.Params[0], &tx); err != nil {
						t.Error(err)
					}
					if len(tx) != 2 {
						t.Error("unexpected account")
					}
					res = "0x"
					switch tx["data"] {
					case hexutil.Encode(callData("sCFXAddr()")):
						if mode == "slowSHUI" {
							<-r.Context().Done()
							return
						}
					case hexutil.Encode(callData("eSpacePoolAddress()")):
						res = common.BytesToHash(pools[1].Address.Bytes()).Hex()
						if mode == "mismatch" {
							res = common.Hash{}.Hex()
						}
					case hexutil.Encode(callData("poolAddress()")):
						res = common.HexToHash("0x84c9fe134d33f61ae7a823ddf623223fb95d2113").Hex()
					case hexutil.Encode(callData("_userShareRatio(address)", common.FromHex("0x8dc66bb7363c4cbda31d82e5c9a8e92970933c26"))):
						if tx["to"] != "cfx:accpx9uxky39pg1hzav757vdej95w1kbcp13d0hvm7" {
							t.Error("wrong upstream")
						}
						res = hexutil.Encode(number(9200))
						if mode == "partial" {
							res = "0x"
						}
					}
				default:
					t.Error(req.Method)
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
			}))
			defer server.Close()
			c, err := NewCoreClient(server.URL, server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if got := c.Rates(context.Background(), 71, pools); len(got) != 0 {
				t.Fatal(got)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
			defer cancel()
			rates := c.Rates(ctx, 1030, pools)
			if mode == "slowSHUI" && (ctx.Err() != context.DeadlineExceeded || rates[pools[4].Address].Share != nil) {
				t.Fatal("expected SHUI timeout")
			}
			got := rates[pools[1].Address]
			if mode == "ok" || mode == "slowSHUI" {
				if fmt.Sprint(got.Share) != "9200" {
					t.Fatal(got)
				}
			} else if got.Share != nil {
				t.Fatal("invalid rate")
			}
		})
	}
}
