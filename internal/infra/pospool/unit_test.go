package pospool

import (
	"context"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

type callFunc func(context.Context, int, string, any, ...any) error

func (f callFunc) Call(c context.Context, i int, m string, r any, a ...any) error {
	return f(c, i, m, r, a...)
}

func TestPoSDeployment(t *testing.T) {
	pools, _ := Pools(71)
	for _, mode := range []string{"ok", "chain", "missing"} {
		c := NewClient(callFunc(func(ctx context.Context, id int, m string, out any, a ...any) error {
			if id != 71 {
				t.Fatal(id)
			}
			switch m {
			case "eth_chainId":
				*out.(*hexutil.Uint64) = 71
				if mode == "chain" {
					*out.(*hexutil.Uint64) = 1030
				}
			case "eth_getCode":
				if mode != "missing" || a[0] != pools[0].Address.Hex() {
					*out.(*hexutil.Bytes) = []byte{1}
				}
			default:
				t.Fatal(m)
			}
			return nil
		}))
		err := c.Verify(t.Context(), 71, rpc.Block{Hash: common.HexToHash("0x1")}, pools[:1])
		if (err == nil) != (mode == "ok") {
			t.Fatal(mode, err)
		}
	}
}

func TestPoSUnitSimulation(t *testing.T) {
	pools, _ := Pools(71)
	b := rpc.Block{Hash: common.HexToHash("0x11")}
	parsed, err := abi.JSON(strings.NewReader(`[{"type":"function","name":"read","outputs":[{"type":"tuple[]","components":[{"name":"success","type":"bool"},{"name":"returnData","type":"bytes"}]}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"ok", "both", "neither", "malformed", "other"} {
		count := 0
		c := NewClient(callFunc(func(ctx context.Context, id int, m string, out any, a ...any) error {
			count++
			msg := a[0].(map[string]string)
			if id != 71 || m != "eth_call" || !strings.HasPrefix(msg["data"], "0x174dea71") || msg["from"] != "" || msg["value"] != "0x6c8754c8f30c080000" {
				t.Fatal(m, msg["value"])
			}
			var results []rpc.Result3
			for range 2 {
				// EVM Error(string) from the documented one-vote precondition.
				reason := "msg.value should be votePower * 1000 ether"
				if mode == "other" {
					reason = "other revert"
				}
				args := abi.Arguments{{Type: abi.Type{T: abi.StringTy}}}
				raw, err := args.Pack(reason)
				if err != nil {
					t.Fatal(err)
				}
				results = append(results, rpc.Result3{Success: mode == "both", ReturnData: append(common.FromHex("0x08c379a0"), raw...)}, rpc.Result3{Success: mode != "neither"})
			}
			raw, err := parsed.Methods["read"].Outputs.Pack(results)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "malformed" {
				raw = raw[:len(raw)-1]
			}
			*out.(*hexutil.Bytes) = raw
			return nil
		}))
		if err := c.VerifyUnits(t.Context(), 71, b, nil); err != nil || count != 0 {
			t.Fatal("nonempty call")
		}
		err := c.VerifyUnits(t.Context(), 71, b, pools)
		if count != 1 || (err == nil) != (mode == "ok") {
			t.Fatal(mode, count, err)
		}
	}
}
