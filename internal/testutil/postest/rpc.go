// Package postest emulates eSpace at a fixed block for PoS integration tests.
package postest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	ethrpc "github.com/ethereum/go-ethereum/rpc"
)

type RPC struct {
	Calls, Simulations, Items int
	Zero, ExtraLock           bool
	Fault                     string
}

func Drip(n int64) *big.Int {
	return new(big.Int).Mul(big.NewInt(n), big.NewInt(1_000_000_000_000_000_000))
}
func word(n *big.Int) []byte { return common.LeftPadBytes(n.Bytes(), 32) }
func words(ns ...int64) []byte {
	var raw []byte
	for _, n := range ns {
		raw = append(raw, word(big.NewInt(n))...)
	}
	return raw
}

func (r *RPC) Call(ctx context.Context, id int, m string, out any, args ...any) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	hash := common.HexToHash("0x11")
	switch m {
	case "eth_chainId":
		*out.(*hexutil.Uint64) = hexutil.Uint64(id)
	case "eth_getBlockByNumber":
		if args[0] != "latest" && r.Fault == "reorg" {
			hash[0] = 1
		}
		raw := `{"number":"0x100000","timestamp":"0x69000000","hash":"` + hash.Hex() + `"}`
		return json.Unmarshal([]byte(raw), out)
	case "eth_getCode":
		*out.(*hexutil.Bytes) = []byte{1}
	case "eth_call":
		b := args[1].(ethrpc.BlockNumberOrHash)
		if b.BlockHash == nil || *b.BlockHash != hash || !b.RequireCanonical {
			return fmt.Errorf("bad block")
		}
		msg := args[0].(map[string]string)
		if !strings.EqualFold(msg["to"], "0xeff0078910f638cd81996cc117bccd3edf2b072f") {
			return fmt.Errorf("bad target")
		}
		if r.Fault == "timeout" {
			return context.DeadlineExceeded
		}
		raw, err := r.aggregate(common.FromHex(msg["data"]))
		if err != nil {
			return err
		}
		*out.(*hexutil.Bytes) = raw
	default:
		return fmt.Errorf("unexpected RPC method %s", m)
	}
	return nil
}

func (r *RPC) aggregate(data []byte) ([]byte, error) {
	// Decode the offsets independently of the production ABI.
	if len(data) < 68 {
		return nil, fmt.Errorf("missing calldata")
	}
	sim := hexutil.Encode(data[:4]) == "0x174dea71"
	n := int(new(big.Int).SetBytes(data[36:68]).Int64())
	if sim {
		r.Simulations++
	} else {
		r.Calls++
		r.Items = n
	}
	var results []rpc.Result3
	for i := range n {
		offset := 68 + int(new(big.Int).SetBytes(data[68+i*32:100+i*32]).Int64())
		if sim {
			offset += 32
		}
		selector := data[offset+128 : offset+132]
		var item rpc.Result3
		item.Success = true
		if sim {
			if i%2 == 0 {
				item.Success = false
				reason := []byte("msg.value should be votePower * 1000 ether")
				item.ReturnData = append(common.FromHex("0x08c379a0"), words(32, int64(len(reason)))...)
				item.ReturnData = append(item.ReturnData, common.RightPadBytes(reason, 64)...)
			} else if r.Fault == "unit" {
				item.Success = false
			}
		} else {
			buf, err := r.read(selector)
			if err != nil {
				return nil, err
			}
			item.ReturnData = buf
			switch {
			case i == 1 && r.Fault == "empty":
				item.ReturnData = nil
			case i == 0 && r.Fault == "revert":
				item.Success = false
			case i == 0 && r.Fault == "truncated":
				item.ReturnData = buf[1:]
			}
		}
		results = append(results, item)
	}
	a, err := abi.JSON(strings.NewReader(`[{"type":"function","name":"read","outputs":[{"type":"tuple[]","components":[{"name":"success","type":"bool"},{"name":"returnData","type":"bytes"}]}]}]`))
	if err != nil {
		return nil, err
	}
	return a.Methods["read"].Outputs.Pack(results)
}
func (r *RPC) read(sel []byte) ([]byte, error) {
	is := func(s string) bool { return bytes.Equal(sel, crypto.Keccak256([]byte(s))[:4]) }
	switch {
	case is("userSummary(address)"):
		if r.Fault == "invalid" {
			return words(7, 5, 3, 3, 0, 0), nil
		}
		if r.Zero {
			return words(0, 0, 0, 0, 0, 0), nil
		}
		return words(9, 5, 3, 3, 0, 0), nil
	case is("userInterest(address)"):
		return words(500000000000000000), nil
	case is("userLockInfo(address)"):
		v := Drip(2000)
		if r.ExtraLock {
			v.Add(v, big.NewInt(1))
		}
		return append(word(v), words(99)...), nil
	case is("withdrawableCfx()"):
		return word(new(big.Int).Sub(Drip(3000), big.NewInt(1))), nil
	case is("getEthBalance(address)"):
		return word(Drip(500)), nil
	}
	return nil, fmt.Errorf("unexpected selector %x", sel)
}
