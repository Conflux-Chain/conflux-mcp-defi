package rpc

import (
	"bytes"
	"context"
	"errors"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethrpc "github.com/ethereum/go-ethereum/rpc"
)

func mustABI(def string) abi.ABI {
	parsed, err := abi.JSON(strings.NewReader(def))
	if err != nil {
		panic(err)
	}
	return parsed
}

var multicallABI = mustABI(`[{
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
}]`)

type Call3Value struct {
	Target       common.Address
	AllowFailure bool
	Value        *big.Int
	CallData     []byte
}

// Aggregate3Value simulates a batch of payable calls. No user account is involved.
func Aggregate3Value(ctx context.Context, source Caller, chainID int, hash common.Hash, contract common.Address, calls []Call3Value) ([]Result3, error) {
	if len(calls) == 0 {
		return nil, nil
	}
	total := new(big.Int)
	for _, c := range calls {
		if c.Target == (common.Address{}) || c.Value == nil || c.Value.Sign() < 0 || total.Add(total, c.Value).BitLen() > 256 {
			return nil, errors.New("invalid Multicall3 payment")
		}
	}
	if source == nil || contract == (common.Address{}) || hash == (common.Hash{}) {
		return nil, errors.New("invalid simulation target")
	}
	data, err := multicallABI.Pack("aggregate3Value", calls)
	if err != nil {
		return nil, errors.New("cannot encode Multicall3 simulation")
	}
	msg := map[string]string{"to": contract.Hex(), "data": hexutil.Encode(data), "value": hexutil.EncodeBig(total)}
	var raw hexutil.Bytes
	if err := source.Call(ctx, chainID, "eth_call", &raw, msg, ethrpc.BlockNumberOrHashWithHash(hash, true)); err != nil {
		return nil, errors.New("cannot simulate Multicall3 batch")
	}
	return decodeResults(raw, len(calls))
}

type Call3 struct {
	Target       common.Address
	AllowFailure bool
	CallData     []byte
}

type Result3 struct {
	Success    bool
	ReturnData []byte
}

// Aggregate3 performs one read-only call. Callers supply only trusted targets and ABI data.
func Aggregate3(ctx context.Context, source Caller, chainID int, hash common.Hash, contract common.Address, calls []Call3) ([]Result3, error) {
	return Aggregate3With(calls, func(data []byte) ([]byte, error) {
		return CallAt(ctx, source, chainID, hash, contract, data)
	})
}

// Aggregate3With shares the ABI and strict result checks across eSpace block
// hashes and Core Space epochs. The caller pins the network and snapshot.
func Aggregate3With(calls []Call3, call func([]byte) ([]byte, error)) ([]Result3, error) {
	if len(calls) == 0 {
		return nil, nil
	}
	data, err := multicallABI.Pack("aggregate3", calls)
	if err != nil {
		return nil, errors.New("cannot encode Multicall3 request")
	}
	raw, err := call(data)
	if err != nil {
		return nil, err
	}
	return decodeResults(raw, len(calls))
}

// Both Multicall3 methods have the same output ABI.
func decodeResults(raw []byte, n int) ([]Result3, error) {
	var results []Result3
	if err := multicallABI.UnpackIntoInterface(&results, "aggregate3", raw); err != nil || len(results) != n {
		return nil, errors.New("incomplete Multicall3 response")
	}
	// Reject overlapping ABI offsets and trailing data even if decoding succeeded.
	canonical, err := multicallABI.Methods["aggregate3"].Outputs.Pack(results)
	if err != nil || !bytes.Equal(raw, canonical) {
		return nil, errors.New("malformed Multicall3 response")
	}
	return results, nil
}
