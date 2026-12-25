package eval

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"unicode/utf8"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

var errABI = errors.New("invalid ABI method, arguments or encoding")

// Only the embedded public catalogue supplies types and method selectors.
var methods = func() map[string]abi.Method {
	types := func(names []string) abi.Arguments {
		args := make(abi.Arguments, len(names))
		for i, name := range names {
			t, err := abi.NewType(name, "", nil)
			if err != nil {
				panic(err)
			}
			args[i].Type = t
		}
		return args
	}
	out := map[string]abi.Method{}
	for _, m := range docs.ABI {
		out[m.Name] = abi.NewMethod(m.Name, m.Name, abi.Function, "", false, false, types(m.Inputs), types(m.Outputs))
	}
	return out
}()

type encodeInput struct {
	Method string `json:"method" jsonschema:"Function name in the abi reference"`
	Args   []any  `json:"args" jsonschema:"ABI order. Use strings for integers, 0x addresses and bytes, and arrays for paths."`
}
type decodeInput struct {
	Method string `json:"method"`
	Mode   string `json:"mode" jsonschema:"input includes the function selector, output is return data"`
	Data   string `json:"data" jsonschema:"0x-prefixed hex bytes"`
}

func encodeABI(_ *Reader, in encodeInput) (any, error) {
	data, err := encodeMethod(in.Method, in.Args)
	if err != nil {
		return nil, err
	}
	return map[string]string{"data": hexutil.Encode(data)}, nil
}

func decodeABI(_ *Reader, in decodeInput) (any, error) {
	raw, err := hexutil.Decode(in.Data)
	if err != nil {
		return nil, errABI
	}
	values, err := decodeMethod(in.Method, in.Mode, raw)
	if err != nil {
		return nil, err
	}
	return map[string]any{"values": values}, nil
}

func validAddress(s string) bool {
	return strings.HasPrefix(s, "0x") && common.IsHexAddress(s)
}

func abiValue(t abi.Type, v any) (any, error) {
	s, _ := v.(string)
	switch t.T {
	case abi.AddressTy:
		if validAddress(s) {
			return common.HexToAddress(s), nil
		}
	case abi.UintTy:
		n, err := integer(s)
		if err == nil && n.Sign() >= 0 && n.BitLen() <= t.Size {
			if t.Size == 64 {
				return n.Uint64(), nil
			}
			return n, nil
		}
	case abi.BytesTy:
		if b, err := hexutil.Decode(s); err == nil {
			return b, nil
		}
	case abi.SliceTy:
		values, ok := v.([]any)
		if !ok || t.Elem.T != abi.AddressTy || len(values) > 16 {
			return nil, errABI
		}
		path := make([]common.Address, len(values))
		for i, a := range values {
			addr, ok := a.(string)
			if !ok || !validAddress(addr) {
				return nil, errABI
			}
			path[i] = common.HexToAddress(addr)
		}
		return path, nil
	}
	return nil, errABI
}

func encodeMethod(name string, args []any) ([]byte, error) {
	m, ok := methods[name]
	if !ok || args == nil || len(args) != len(m.Inputs) {
		return nil, errABI
	}
	values := make([]any, len(args))
	for i, arg := range args {
		v, err := abiValue(m.Inputs[i].Type, arg)
		if err != nil {
			return nil, err
		}
		values[i] = v
	}
	raw, err := m.Inputs.Pack(values...)
	if err != nil {
		return nil, errABI
	}
	return append(bytes.Clone(m.ID), raw...), nil
}

func decodeMethod(name, mode string, raw []byte) ([]any, error) {
	m, ok := methods[name]
	if !ok {
		return nil, errABI
	}
	args := m.Outputs
	switch mode {
	case "input":
		if !bytes.HasPrefix(raw, m.ID) {
			return nil, errABI
		}
		raw = raw[len(m.ID):]
		args = m.Inputs
	case "output":
	default:
		return nil, errABI
	}
	values, err := args.Unpack(raw)
	if err != nil {
		return nil, errABI
	}
	canonical, err := args.Pack(values...)
	if err != nil || !bytes.Equal(canonical, raw) {
		return nil, errABI
	}
	for i, v := range values {
		switch x := v.(type) {
		case *big.Int:
			t := args[i].Type
			if t.T == abi.UintTy && x.BitLen() > t.Size {
				return nil, errABI
			}
			if t.T == abi.IntTy && !fitsSigned(x, t.Size) {
				return nil, errABI
			}
			values[i] = x.String()
		case uint8, uint16, uint32, uint64:
			values[i] = fmt.Sprint(x)
		case []*big.Int:
			list := make([]string, len(x))
			for j, n := range x {
				list[j] = n.String()
			}
			values[i] = list
		case []byte:
			values[i] = hexutil.Encode(x)
		case string:
			if !utf8.ValidString(x) {
				return nil, errABI
			}
		}
	}
	return values, nil
}

func fitsSigned(n *big.Int, bits int) bool {
	if n.Sign() < 0 {
		n = new(big.Int).Not(n)
	}
	return n.BitLen() < bits
}

type contractInput struct {
	ChainID int    `json:"chainId"`
	Source  string `json:"source" jsonschema:"espace or core"`
	Calls   []struct {
		To     string `json:"to" jsonschema:"0x contract address"`
		Method string `json:"method" jsonschema:"Read method in the abi reference"`
		Args   []any  `json:"args" jsonschema:"ABI order. Pass integers as strings. Use [] for no arguments."`
		Value  string `json:"value,omitempty" jsonschema:"Drip for simulated staking unit checks only"`
	} `json:"calls" jsonschema:"1 to 96 independent calls on the same network"`
}

type contractResult struct {
	Success bool   `json:"success"`
	Values  []any  `json:"values,omitempty"`
	Revert  string `json:"revert,omitempty"`
}

func readContracts(r *Reader, in contractInput) (any, error) {
	if in.ChainID != r.s.chainID || len(in.Calls) == 0 || len(in.Calls) > 96 {
		return nil, errArgs
	}
	plain := make([]rpc.Call3, len(in.Calls))
	paid := make([]rpc.Call3Value, len(in.Calls))
	total := new(big.Int)
	for i, c := range in.Calls {
		if !validAddress(c.To) || c.Method == "transfer" || c.Method == "approve" {
			return nil, errArgs
		}
		data, err := encodeMethod(c.Method, c.Args)
		if err != nil {
			return nil, err
		}
		to := common.HexToAddress(c.To)
		value := new(big.Int)
		if c.Value != "" {
			value, err = integer(c.Value)
			if err != nil || c.Method != "increaseStake" || value.Sign() <= 0 || total.Add(total, value).BitLen() > 256 {
				return nil, errArgs
			}
		}
		plain[i] = rpc.Call3{Target: to, AllowFailure: true, CallData: data}
		paid[i] = rpc.Call3Value{Target: to, AllowFailure: true, Value: value, CallData: data}
	}
	method, addr, block := "eth_call", multicall, r.s.hash.Hex()
	var tag any = map[string]any{"blockHash": block, "requireCanonical": true}
	switch in.Source {
	case "core":
		if r.s.epoch == "" || total.Sign() != 0 {
			return nil, ErrUnsupported
		}
		method, addr, block, tag = "cfx_call", coreMulticall, r.s.epoch, r.s.epoch
	case "espace":
	default:
		return nil, ErrUnsupported
	}
	var data []byte
	var err error
	if total.Sign() > 0 {
		data, err = multiABI.Pack("aggregate3Value", paid)
	} else {
		data, err = multiABI.Pack("aggregate3", plain)
	}
	if err != nil {
		return nil, errABI
	}
	tx := callParams{To: addr, Data: hexutil.Encode(data), Value: quantity(total)}
	params, err := json.Marshal([]any{tx, tag})
	if err != nil {
		return nil, errArgs
	}
	raw, err := r.Query(Request{in.ChainID, in.Source, method, params})
	if err != nil {
		return nil, err
	}
	var encoded hexutil.Bytes
	var results []rpc.Result3
	if json.Unmarshal(raw, &encoded) != nil || multiABI.UnpackIntoInterface(&results, "aggregate3", encoded) != nil || len(results) != len(in.Calls) {
		return nil, errABI
	}
	out := make([]contractResult, len(results))
	for i, res := range results {
		if !res.Success {
			out[i].Revert = hexutil.Encode(res.ReturnData)
			continue
		}
		values, err := decodeMethod(in.Calls[i].Method, "output", res.ReturnData)
		if err != nil {
			return nil, err
		}
		out[i] = contractResult{Success: true, Values: values}
	}
	return map[string]any{"chainId": in.ChainID, "block": block, "results": out}, nil
}
