package pospool

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCoreBridgeAssociation(t *testing.T) {
	for _, mode := range []string{"ok", "chain", "mismatch", "partial"} {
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
			c, err := NewCoreClient(server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if got := c.Rates(context.Background(), 71, pools); len(got) != 0 {
				t.Fatal(got)
			}
			got := c.Rates(t.Context(), 1030, pools)[pools[1].Address]
			if mode == "ok" {
				if fmt.Sprint(got.Share) != "9200" {
					t.Fatal(got)
				}
			} else if got.Share != nil {
				t.Fatal("invalid rate")
			}
		})
	}
}
