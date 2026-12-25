package pospool

import (
	"context"
	"encoding/json"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/postest"
)

func packResults(t *testing.T, results []rpc.Result3) []byte {
	t.Helper()
	a, err := abi.JSON(strings.NewReader(`[{"type":"function","name":"read","outputs":[{"type":"tuple[]","components":[{"name":"success","type":"bool"},{"name":"returnData","type":"bytes"}]}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := a.Methods["read"].Outputs.Pack(results)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func number(n int64) []byte { return common.LeftPadBytes(big.NewInt(n).Bytes(), 32) }

func TestTestnetPoolShareMethods(t *testing.T) {
	pools, _ := Pools(71)
	r := &postest.RPC{Fault: "empty"}
	rates := NewClient(r).Rates(t.Context(), 71, pools)
	if len(r.Subcalls) != 4 || r.Calls != 1 {
		t.Fatal("expected one batch with four reads")
	}
	for i, want := range []string{"0x48f1520a", "0xe83f9028"} {
		q := r.Subcalls[2*i+1]
		if q.Target != pools[i].Address || !q.AllowFailure || hexutil.Encode(q.Data) != want {
			t.Errorf("%s share call: %v", pools[i].Name, q)
		}
	}
	if rates[pools[0].Address].Share != nil || rates[pools[0].Address].Annual == nil || rates[pools[1].Address].Share == nil {
		t.Fatal("missing e-test5 share must only affect its own fee")
	}
}

func TestPoSRateIsolation(t *testing.T) {
	n := int64(734)
	shuiAnnual := int64(1000)
	c := NewClient(callFunc(func(ctx context.Context, id int, m string, out any, args ...any) error {
		switch m {
		case "eth_chainId":
			*out.(*hexutil.Uint64) = 1030
		case "eth_getBlockByNumber":
			return json.Unmarshal([]byte(`{"number":"0x5","timestamp":"0x7","hash":"`+common.HexToHash("0x1").Hex()+`"}`), out)
		case "eth_call":
			*out.(*hexutil.Bytes) = packResults(t, []rpc.Result3{
				{Success: true, ReturnData: number(n)}, {Success: false}, {Success: true, ReturnData: []byte{}}, {Success: true, ReturnData: number(10000)},
				{Success: false}, {Success: true, ReturnData: number(shuiAnnual)}, {Success: false},
			})
		default:
			t.Fatal(m)
		}
		return nil
	}))
	pools, _ := Pools(1030)
	for range 2 {
		got := c.Rates(t.Context(), 1030, pools)
		a, b := got[pools[0].Address], got[pools[1].Address]
		if a.Annual == nil || a.Annual.Int64() != n || a.Share != nil || b.Annual != nil || b.Share == nil || b.Share.Int64() != 10000 {
			t.Fatal(got)
		}
		shui := got[pools[4].Address]
		if shuiAnnual == 1000 && shui.Annual != nil || shuiAnnual != 1000 && (shui.Annual == nil || shui.Annual.Int64() != shuiAnnual) {
			t.Fatal("SHUI annual rate must be independent of the bridge read", shui)
		}
		shuiAnnual++
		n++
	}
}
