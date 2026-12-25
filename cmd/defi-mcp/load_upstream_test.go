package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethrpc "github.com/ethereum/go-ethereum/rpc"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/postest"
)

// Keep accounting outside the application. One source serves a single network,
// dependency and tool. Scan is counted separately from JSON-RPC.
type loadSource struct {
	t                         *testing.T
	id                        int
	kind                      string
	calls                     map[string]map[string]string
	requests, subcalls, quota atomic.Int64
	mode                      atomic.Value // string, switched between completed phases
}

type loadCount struct{ requests, subcalls int64 }

func newLoadSource(t *testing.T, id int, kind string, calls map[string]map[string]string) *loadSource {
	s := &loadSource{t: t, id: id, kind: kind, calls: calls}
	s.quota.Store(math.MaxInt64)
	return s
}

func (s *loadSource) take() loadCount {
	return loadCount{s.requests.Swap(0), s.subcalls.Swap(0)}
}

type loadRPC struct {
	ID     json.RawMessage
	Method string
	Params []json.RawMessage
}

func (q loadRPC) subcalls() int64 {
	if (q.Method != "eth_call" && q.Method != "cfx_call") || len(q.Params) == 0 {
		return 0
	}
	var msg struct{ Data hexutil.Bytes }
	if json.Unmarshal(q.Params[0], &msg) != nil || len(msg.Data) < 68 {
		return 0
	}
	// aggregate3 and aggregate3Value with a single dynamic tuple array.
	switch hexutil.Encode(msg.Data[:4]) {
	case "0x82ad56cb", "0x174dea71":
		if common.BytesToHash(msg.Data[4:36]) == common.HexToHash("0x20") {
			return common.BytesToHash(msg.Data[36:68]).Big().Int64()
		}
	}
	return 0
}

func (s *loadSource) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var calls []loadRPC
	batch := false
	units := int64(1)
	if s.kind != "scan" {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			s.t.Error(err)
			return
		}
		raw = bytes.TrimSpace(raw)
		batch = bytes.HasPrefix(raw, []byte("["))
		if !batch {
			raw = append(append([]byte{'['}, raw...), ']')
		}
		if json.Unmarshal(raw, &calls) != nil || len(calls) == 0 {
			s.t.Error("invalid RPC request")
			return
		}
		units = int64(len(calls))
		for _, q := range calls {
			s.subcalls.Add(q.subcalls())
		}
	}
	// Debit attempts even if a request is rejected or the caller times out.
	s.requests.Add(units)
	remaining := s.quota.Add(-units)
	mode := s.mode.Load()
	time.Sleep(2 * time.Millisecond)
	switch {
	case remaining < 0:
		w.WriteHeader(http.StatusTooManyRequests)
		return
	case mode == "503":
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	case mode == "timeout":
		// Let the real client deadline cancel the request.
		select {
		case <-r.Context().Done():
		case <-time.After(32 * time.Second):
			s.t.Error("upstream request was not cancelled")
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if s.kind == "scan" {
		if r.URL.Path != "/account/tokens" || r.URL.Query().Get("account") != swapOwner {
			s.t.Error("unexpected Scan query")
		}
		fmt.Fprintf(w, `{"status":"1","result":{"total":1,"list":[{"type":"native","amount":"0","priceInUSDT":"1","priceSource":"sample","priceUpdatedAt":%q}]}}`, time.Now().UTC().Format(time.RFC3339))
		return
	}
	replies := make([]map[string]any, 0, len(calls))
	for _, q := range calls {
		replies = append(replies, map[string]any{"jsonrpc": "2.0", "id": q.ID, "result": s.reply(r, q)})
	}
	if batch {
		_ = json.NewEncoder(w).Encode(replies)
	} else {
		_ = json.NewEncoder(w).Encode(replies[0])
	}
}

func (s *loadSource) reply(r *http.Request, q loadRPC) any {
	switch q.Method {
	case "eth_chainId":
		return fmt.Sprintf("0x%x", s.id)
	case "eth_getBlockByNumber":
		return map[string]string{"hash": common.HexToHash("0x11").Hex(), "timestamp": "0x69000000", "number": "0x100000"}
	case "eth_getCode":
		return "0x01"
	case "eth_call":
		var msg map[string]string
		var at ethrpc.BlockNumberOrHash
		if len(q.Params) != 2 || json.Unmarshal(q.Params[0], &msg) != nil || json.Unmarshal(q.Params[1], &at) != nil {
			break
		}
		// The existing fixture tracks calls, so give each request its own copy.
		var raw hexutil.Bytes
		if err := new(postest.RPC).Call(r.Context(), s.id, q.Method, &raw, msg, at); err != nil {
			s.t.Error(err)
		}
		return raw
	case "cfx_getStatus":
		if s.id == 1030 {
			return map[string]string{"chainId": "0x405"}
		}
		return map[string]string{"chainId": "0x1"}
	case "cfx_epochNumber":
		return "0x123"
	case "cfx_call":
		var msg map[string]string
		if len(q.Params) != 2 || string(q.Params[1]) != `"0x123"` || json.Unmarshal(q.Params[0], &msg) != nil {
			break
		}
		if value, ok := s.calls[msg["to"]][msg["data"]]; ok {
			if value == "dynamic" {
				return fmt.Sprintf("0x%064x", 9000)
			}
			return value
		}
	}
	s.t.Errorf("unexpected %s call on %d: %s", s.kind, s.id, q.Method)
	return nil
}

// Complete the #22 samples with ABC and PHX V2 so the healthy run reads all pools.
func loadCoreSamples() map[int]map[string]map[string]string {
	mainnet, testnet := poolFeeSamples()
	addr := func(s string) string { return common.HexToHash(s).Hex() }
	word := func(n int) string { return fmt.Sprintf("0x%064x", n) }
	mainnet["cfx:acg6p471g28e3trdd0bsnwrj7ey1be36e2d3y69xdt"] = map[string]string{
		"0x47608ec7": addr("0xb6eb7aa86f3886b6edc0fc1c826221b1fb26e437"), "0x1755ff21": addr("0x84c9fe134d33f61ae7a823ddf623223fb95d2113"),
	}
	mainnet["cfx:accpx9uxky39pg1hzav757vdej95w1kbcp13d0hvm7"] = map[string]string{
		"0xbd0b2dad" + addr("0x8dc66bb7363c4cbda31d82e5c9a8e92970933c26")[2:]: word(9200),
	}
	mainnet["cfx:acczppb3z0dwnv1jcm5zbzxg9m6z1rjmueb8rajsb0"] = map[string]string{
		"0xe6a3665f": addr("0xa11ad495c3bf53c19368313a894ba49bc26e7f92"), "0xf4876501": addr("0x868bd2edb59558c25f77b376a2efd814e7e356da"),
		"0xc11a5630": word(1_000_000_000), "0xeaf4ccdc": word(100_000_000), "0x61a72da7": word(11389),
	}
	mainnet["cfx:acdj1y1r00mzvuw9s831rj1t5amst2405jv582syu0"] = map[string]string{
		"0xbd0b2dad" + addr("0x85563039ad8725c6e812b750d666fab95bb50a81")[2:]: word(10000),
	}
	return map[int]map[string]map[string]string{1030: mainnet, 71: testnet}
}
