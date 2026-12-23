package rpc

import (
	"bytes"
	"context"
	"errors"

	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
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
}]`)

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
	if len(calls) == 0 {
		return nil, nil
	}
	data, err := multicallABI.Pack("aggregate3", calls)
	if err != nil {
		return nil, errors.New("cannot encode Multicall3 response")
	}
	raw, err := CallAt(ctx, source, chainID, hash, contract, data)
	if err != nil {
		return nil, err
	}
	var results []Result3
	if err := multicallABI.UnpackIntoInterface(&results, "aggregate3", raw); err != nil || len(results) != len(calls) {
		return nil, errors.New("incomplete Multicall3 response")
	}
	// Reject overlapping ABI offsets and trailing data even if decoding succeeded.
	canonical, err := multicallABI.Methods["aggregate3"].Outputs.Pack(results)
	if err != nil || !bytes.Equal(raw, canonical) {
		return nil, errors.New("malformed Multicall3 response")
	}
	return results, nil
}
