package eval

import (
	"bytes"
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
)

func TestMulticallOrderAndCost(t *testing.T) {
	s := snapshot(t, 3)
	r := s.Reader()
	d, _ := swappi.DeploymentFor(1030)
	token := common.HexToAddress(usdt0)
	calls := []rpc.Call3{{Target: token, CallData: common.FromHex(balanceData)}, {Target: token, CallData: common.FromHex("0x313ce567")}}
	out, err := rpc.Aggregate3(t.Context(), r, 1030, s.hash, d.Multicall3, calls)
	if err != nil || len(out) != 2 || new(big.Int).SetBytes(out[0].ReturnData).Int64() != 150000000 || new(big.Int).SetBytes(out[1].ReturnData).Int64() != 6 {
		t.Fatal(out, err)
	}
	q := func(i int) Request {
		return request("espace", "eth_call", map[string]string{"to": usdt0, "data": hexutil.Encode(calls[i].CallData)}, "latest")
	}
	results := r.Batch([]Request{q(0), q(1)})
	for i, res := range results {
		if res.Err != nil || !bytes.Equal(res.Data, []byte(`"`+hexutil.Encode(out[i].ReturnData)+`"`)) {
			t.Fatal(i, res)
		}
	}
	h := r.History()
	if len(h) != 3 || len(h[0].Subcalls) != 2 || h[0].Subcalls[0] != h[1].Key || h[0].Subcalls[1] != h[2].Key {
		t.Fatal(h)
	}
	if calls, subs := r.RPCCounts(); calls != 3 || subs != 2 {
		t.Fatalf("calls=%d subcalls=%d", calls, subs)
	}
	r.Batch([]Request{q(0), request("espace", "eth_call", "invalid")})
	if calls, subs := r.RPCCounts(); calls != 5 || subs != 2 {
		t.Fatalf("failed batch item was free: %d, %d", calls, subs)
	}
	estimate := Request{1030, "espace", "eth_estimateGas", []byte(h[0].Key.Params)}
	if _, err := r.Query(estimate); !errors.Is(err, ErrUnsupported) {
		t.Fatal("estimate cannot return aggregate data", err)
	}
	delete(s.records, h[1].Key)
	calls[0].AllowFailure = true
	if _, err := rpc.Aggregate3(t.Context(), r, 1030, s.hash, d.Multicall3, calls); err == nil || !errors.Is(CheckPair(s.Reader(), r), ErrMissing) {
		t.Fatal("missing subcall treated as a revert")
	}
}

func TestMulticallRevertAndValue(t *testing.T) {
	s := snapshot(t, 1)
	r := s.Reader()
	d, _ := swappi.DeploymentFor(1030)
	pools, _ := pospool.Pools(1030)
	data := calldata("increaseStake(uint64)", big.NewInt(1))
	calls := []rpc.Call3Value{
		{Target: pools[0].Address, Value: pools[0].Unit, CallData: data},
		{Target: pools[0].Address, Value: big.NewInt(1_000_000_000_000_000_000), CallData: data, AllowFailure: true},
	}
	out, err := rpc.Aggregate3Value(t.Context(), r, 1030, s.hash, d.Multicall3, calls)
	if err != nil || len(out) != 2 || !out[0].Success || out[1].Success || len(out[1].ReturnData) == 0 {
		t.Fatal(out, err)
	}
	calls[1].AllowFailure = false
	if _, err := rpc.Aggregate3Value(t.Context(), r, 1030, s.hash, d.Multicall3, calls); err == nil {
		t.Fatal("ignored mandatory revert")
	}
	raw, err := multiABI.Pack("aggregate3Value", calls)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{raw, raw[:20], append(raw, 0)} {
		q := request("espace", "eth_call", map[string]string{"to": d.Multicall3.Hex(), "value": "0x1", "data": hexutil.Encode(bad)}, "latest")
		if _, err := r.Query(q); !errors.Is(err, ErrUnsupported) {
			t.Fatal("invalid value or encoding accepted", err)
		}
	}
	if err := CheckPair(r, s.Reader()); err != nil {
		t.Fatal(err)
	}
}

func TestMulticallCoreEpoch(t *testing.T) {
	r := snapshot(t, 7).Reader()
	calls := []rpc.Call3{{Target: common.HexToAddress("0x84c9fe134d33f61ae7a823ddf623223fb95d2113"), CallData: common.FromHex("0xbd0b2dad0000000000000000000000008dc66bb7363c4cbda31d82e5c9a8e92970933c26")}}
	got, err := rpc.Aggregate3With(calls, func(data []byte) ([]byte, error) {
		tx := map[string]string{"to": "cfx:acevn2d3dr6vh4jca28c6cmvkktsg7r8n25vp9hnmw", "data": hexutil.Encode(data)}
		if _, err := r.Query(request("core", "cfx_call", tx, "0x124")); !errors.Is(err, ErrUnsupported) {
			t.Fatal(err)
		}
		raw, err := r.Query(request("core", "cfx_call", tx, "0x123"))
		if err != nil {
			return nil, err
		}
		return hexutil.Decode(string(raw[1 : len(raw)-1]))
	})
	if err != nil || len(got) != 1 || new(big.Int).SetBytes(got[0].ReturnData).Int64() != 9000 {
		t.Fatal(got, err)
	}
}
