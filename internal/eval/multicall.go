package eval

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

const (
	multicall     = "0xeff0078910f638cd81996cc117bccd3edf2b072f"
	coreMulticall = "cfx:acevn2d3dr6vh4jca28c6cmvkktsg7r8n25vp9hnmw"
)

var multiABI = func() abi.ABI {
	a, err := abi.JSON(strings.NewReader(`[{
	"type":"function","name":"aggregate3",
	"inputs":[{"name":"calls","type":"tuple[]","components":[
		{"name":"target","type":"address"},{"name":"allowFailure","type":"bool"},{"name":"callData","type":"bytes"}
	]}],
	"outputs":[{"name":"returnData","type":"tuple[]","components":[
		{"name":"success","type":"bool"},{"name":"returnData","type":"bytes"}
	]}]
},{
    "type":"function","name":"aggregate3Value","stateMutability":"payable",
    "inputs":[{"name":"calls","type":"tuple[]","components":[
        {"name":"target","type":"address"},{"name":"allowFailure","type":"bool"},
        {"name":"value","type":"uint256"},{"name":"callData","type":"bytes"}
    ]}],
    "outputs":[{"name":"returnData","type":"tuple[]","components":[
        {"name":"success","type":"bool"},{"name":"returnData","type":"bytes"}
    ]}]
}]`))
	if err != nil {
		panic(err)
	}
	return a
}()

func (s Snapshot) isAggregate(source string, tx callParams) bool {
	if source == "core" {
		return s.chainID == 1030 && s.epoch != "" && tx.To == coreMulticall
	}
	return tx.To == multicall && (strings.HasPrefix(tx.Data, "0x82ad56cb") || strings.HasPrefix(tx.Data, "0x174dea71"))
}

func unpackCalls(data []byte) ([]rpc.Call3Value, error) {
	if len(data) < 4 {
		return nil, ErrUnsupported
	}
	m, err := multiABI.MethodById(data[:4])
	if err != nil {
		return nil, ErrUnsupported
	}
	values, err := m.Inputs.Unpack(data[4:])
	if err != nil {
		return nil, ErrUnsupported
	}
	encoded, err := m.Inputs.Pack(values...)
	if err != nil || !bytes.Equal(data[4:], encoded) {
		return nil, ErrUnsupported
	}
	var calls []rpc.Call3Value
	if m.Name == "aggregate3" {
		var plain []rpc.Call3
		if m.Inputs.Copy(&plain, values) != nil {
			return nil, ErrUnsupported
		}
		for _, c := range plain {
			calls = append(calls, rpc.Call3Value{Target: c.Target, AllowFailure: c.AllowFailure, Value: new(big.Int), CallData: c.CallData})
		}
	} else if m.Inputs.Copy(&calls, values) != nil {
		return nil, ErrUnsupported
	}
	if len(calls) == 0 || len(calls) > 256 {
		return nil, ErrUnsupported
	}
	return calls, nil
}

func (s Snapshot) aggregate(source string, tx callParams, e *ReadEvent) (json.RawMessage, error) {
	data, err := hexutil.Decode(tx.Data)
	if err != nil || tx.From != "" {
		return nil, ErrUnsupported
	}
	calls, err := unpackCalls(data)
	if err != nil {
		return nil, err
	}
	method := "eth_call"
	if source == "core" {
		if !strings.HasPrefix(tx.Data, "0x82ad56cb") {
			return nil, ErrUnsupported
		}
		method = "cfx_call"
	}
	total := new(big.Int)
	for _, c := range calls {
		total.Add(total, c.Value)
	}
	if total.BitLen() > 256 || quantity(total) != tx.Value {
		return nil, ErrUnsupported
	}

	out := make([]rpc.Result3, len(calls))
	for i, c := range calls {
		sub := callParams{To: strings.ToLower(c.Target.Hex()), Data: hexutil.Encode(c.CallData), Value: quantity(c.Value)}
		k := s.key(source, method, sub)
		e.Subcalls = append(e.Subcalls, k)
		raw, err := s.lookup(k, e)
		var revert *rpc.RevertError
		switch {
		case errors.As(err, &revert) && c.AllowFailure:
			out[i].ReturnData = revert.Data
		case err != nil:
			// Only a recorded contract revert may be swallowed by allowFailure.
			return nil, err
		default:
			var b hexutil.Bytes
			if err := json.Unmarshal(raw, &b); err != nil {
				return nil, err
			}
			out[i] = rpc.Result3{Success: true, ReturnData: b}
		}
	}
	encoded, err := multiABI.Methods["aggregate3"].Outputs.Pack(out)
	if err != nil {
		return nil, err
	}
	return json.Marshal(hexutil.Encode(encoded))
}

func quantity(n *big.Int) string {
	if n.Sign() == 0 {
		return ""
	}
	return hexutil.EncodeBig(n)
}
