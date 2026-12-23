// Package v3test supplies deterministic read-only contract responses to swap tests.
package v3test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethrpc "github.com/ethereum/go-ethereum/rpc"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	w "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
)

type RPC struct {
	Base             infrarpc.Caller
	D                w.Deployment
	ID               int
	Hash             common.Hash
	In, Out          common.Address
	Loss             [2]int64
	Fault            string
	Batches, Headers int
	batch            abi.Method
}

func New(t *testing.T, id int, hash common.Hash, base infrarpc.Caller) *RPC {
	d, _ := w.DeploymentFor(id)
	a, err := abi.JSON(strings.NewReader(`[{"type":"function","name":"aggregate3","inputs":[{"type":"tuple[]","components":[{"name":"target","type":"address"},{"name":"allowFailure","type":"bool"},{"name":"callData","type":"bytes"}]}],"outputs":[{"type":"tuple[]","components":[{"name":"success","type":"bool"},{"name":"returnData","type":"bytes"}]}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	return &RPC{ID: id, D: d, Hash: hash, Base: base, In: d.WCFX, Out: d.Candidates[3], Loss: [2]int64{1, 2}, batch: a.Methods["aggregate3"]}
}

func (r *RPC) Candidate(split bool) string {
	path := func(pool, fee, amount int) string {
		return fmt.Sprintf(`[{"type":"v3-pool","address":"0x%040x","tokenIn":{"chainId":%d,"address":"%s"},"tokenOut":{"chainId":%d,"address":"%s"},"fee":"%d","amountIn":"%d","amountOut":"%d"}]`, pool, r.ID, r.In, r.ID, r.Out, fee, amount, amount)
	}
	routes := path(17, 500, 1000)
	if split {
		routes = path(17, 500, 650) + "," + path(18, 3000, 350)
	}
	return `{"blockNumber":"1","route":[` + routes + "]}"
}

func (r *RPC) Call(ctx context.Context, id int, method string, result any, args ...any) error {
	if id != r.ID {
		return errors.New("wrong chain")
	}
	if method == "eth_getBlockByNumber" {
		r.Headers++
	}
	if method == "eth_call" {
		tx := args[0].(map[string]string)
		target := common.HexToAddress(tx["to"])
		switch target {
		case r.D.Router, r.D.Quoter:
			val := r.D.Factory
			if tx["data"] == "0x4aa4a4fc" {
				val = r.D.WCFX
			}
			*result.(*hexutil.Bytes) = common.LeftPadBytes(val.Bytes(), 32)
			return nil
		case r.D.Multicall3:
			data := hexutil.MustDecode(tx["data"])
			unpack, err := r.batch.Inputs.Unpack(data[4:])
			if err != nil {
				return err
			}
			calls := *abi.ConvertType(unpack[0], new([]infrarpc.Call3)).(*[]infrarpc.Call3)
			if calls[0].Target == r.D.Factory || calls[0].Target == r.D.Quoter || hexutil.Encode(calls[0].CallData[:4]) == "0x3850c7bd" {
				pin := args[1].(ethrpc.BlockNumberOrHash)
				if !pin.RequireCanonical || pin.BlockHash == nil || *pin.BlockHash != r.Hash {
					return errors.New("wrong block")
				}
				r.Batches++
				if r.Fault == "batch" {
					return errors.New("sensitive batch error")
				}
				answers := make([]infrarpc.Result3, len(calls))
				for i, c := range calls {
					v := r.reply(c)
					answers[i] = infrarpc.Result3{Success: v != nil, ReturnData: v}
				}
				raw, err := r.batch.Outputs.Pack(answers)
				*result.(*hexutil.Bytes) = raw
				return err
			}
		}
	}
	if r.Base != nil {
		return r.Base.Call(ctx, id, method, result, args...)
	}
	var reply any
	switch method {
	case "eth_chainId":
		reply = hexutil.EncodeUint64(uint64(id))
	case "eth_getCode":
		reply = "0x1234"
	case "eth_getBlockByNumber":
		reply = map[string]any{"number": "0x10", "timestamp": "0x60", "hash": r.Hash}
	default:
		return errors.New("unknown RPC")
	}
	b, _ := json.Marshal(reply)
	return json.Unmarshal(b, result)
}

func (r *RPC) reply(call infrarpc.Call3) []byte {
	b := call.CallData
	if r.Fault == "multihop" || r.Fault == "partial-hop" {
		return r.multiHopReply(call)
	}
	switch hexutil.Encode(b[:4]) {
	case "0x1698ee82":
		a, z := common.BytesToAddress(b[4:36]), common.BytesToAddress(b[36:68])
		fee := new(big.Int).SetBytes(b[68:]).Uint64()
		if r.Fault != "empty" && ((a == r.In && z == r.Out) || (a == r.Out && z == r.In)) {
			if fee == 500 {
				return common.LeftPadBytes([]byte{17}, 32)
			}
			if fee == 3000 {
				return common.LeftPadBytes([]byte{18}, 32)
			}
		}
		return make([]byte, 32)
	case "0x3850c7bd":
		if call.Target != common.HexToAddress("0x11") && call.Target != common.HexToAddress("0x12") {
			return nil
		}
		slot := make([]byte, 224)
		slot[19] = 1
		slot[223] = 1
		return slot
	case "0xcdca1753", "0x2f80bb1d":
		input := b[0] == 0xcd
		if new(big.Int).SetBytes(b[68:100]).Int64() != 43 {
			return nil
		}
		path := b[100:143]
		fee := new(big.Int).SetBytes(path[20:23]).Uint64()
		idx := 0
		if fee == 3000 {
			idx = 1
		}
		a, z := r.In, r.Out
		if !input {
			a, z = z, a
		}
		if common.BytesToAddress(path[:20]) != a || common.BytesToAddress(path[23:]) != z || r.Fault == "revert" || r.Fault == "first" && idx == 0 {
			return nil
		}
		amount := new(big.Int).SetBytes(b[36:68])
		loss := big.NewInt(r.Loss[idx])
		if input {
			amount.Sub(amount, loss)
		} else {
			amount.Add(amount, loss)
			if r.Fault == "partial" && idx == 0 {
				amount.Sub(amount, big.NewInt(1))
			}
		}
		if amount.Sign() <= 0 {
			return nil
		}
		return amount.FillBytes(make([]byte, 32))
	}
	return nil
}

// A direct pool loses ten units. Each pool on the three-hop route loses one.
// The middle pool can also report a nominal output after a partial fill.
func (r *RPC) multiHopReply(call infrarpc.Call3) []byte {
	b := call.CallData
	tokens := []common.Address{r.In, r.D.Candidates[1], r.D.Candidates[2], r.Out}
	fees := []int64{500, 10000, 3000}
	edge := func(a, z common.Address, fee int64) int {
		for i, f := range fees {
			if tokens[i] == a && tokens[i+1] == z && f == fee {
				return i
			}
		}
		if a == r.In && z == r.Out && fee == 3000 {
			return 3
		}
		return -1
	}
	switch hexutil.Encode(b[:4]) {
	case "0x1698ee82":
		a, z := common.BytesToAddress(b[4:36]), common.BytesToAddress(b[36:68])
		fee := new(big.Int).SetBytes(b[68:]).Int64()
		i := max(edge(a, z, fee), edge(z, a, fee))
		if i < 0 {
			return make([]byte, 32)
		}
		return common.LeftPadBytes([]byte{byte(17 + i)}, 32)
	case "0x3850c7bd":
		slot := make([]byte, 224)
		slot[19], slot[223] = 1, 1
		return slot
	case "0xcdca1753", "0x2f80bb1d":
		input := b[0] == 0xcd
		n := int(new(big.Int).SetBytes(b[68:100]).Int64())
		if n < 43 || n > len(b)-100 || (n-20)%23 != 0 {
			return nil
		}
		path := b[100 : 100+n]
		amount := new(big.Int).SetBytes(b[36:68]).Int64()
		for len(path) > 20 {
			a, z := common.BytesToAddress(path[:20]), common.BytesToAddress(path[23:43])
			if !input {
				a, z = z, a
			}
			i := edge(a, z, new(big.Int).SetBytes(path[20:23]).Int64())
			if i < 0 {
				return nil
			}
			delta := int64(1)
			if i == 3 {
				delta = 10
			}
			if input {
				amount -= delta
			} else {
				amount += delta
				if i == 1 && r.Fault == "partial-hop" {
					amount--
				}
			}
			path = path[23:]
		}
		return big.NewInt(amount).FillBytes(make([]byte, 32))
	}
	return nil
}
