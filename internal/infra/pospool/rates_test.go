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

func TestPoSRateIsolation(t *testing.T) {
	n := int64(734)
	c := NewClient(callFunc(func(ctx context.Context, id int, m string, out any, args ...any) error {
		switch m {
		case "eth_chainId":
			*out.(*hexutil.Uint64) = 1030
		case "eth_getBlockByNumber":
			return json.Unmarshal([]byte(`{"number":"0x5","timestamp":"0x7","hash":"`+common.HexToHash("0x1").Hex()+`"}`), out)
		case "eth_call":
			*out.(*hexutil.Bytes) = packResults(t, []rpc.Result3{
				{Success: true, ReturnData: number(n)}, {Success: false}, {Success: true, ReturnData: []byte{}}, {Success: true, ReturnData: number(10000)}, {Success: true, ReturnData: number(1000)},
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
		if a.Annual == nil || a.Annual.Int64() != n || a.Share != nil || b.Annual != nil || b.Share == nil || b.Share.Int64() != 10000 || got[pools[4].Address].Annual != nil {
			t.Fatal(got)
		}
		n++
	}
}
