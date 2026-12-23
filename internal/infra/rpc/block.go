package rpc

import (
	"context"
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethrpc "github.com/ethereum/go-ethereum/rpc"
)

type Block struct {
	Number, Timestamp uint64
	Hash              common.Hash
}

func LatestBlock(ctx context.Context, source Caller, chainID int) (Block, error) {
	var h struct {
		Number, Timestamp *hexutil.Uint64
		Hash              common.Hash
	}
	if err := source.Call(ctx, chainID, "eth_getBlockByNumber", &h, "latest", false); err != nil || h.Number == nil || h.Timestamp == nil || h.Hash == (common.Hash{}) {
		return Block{}, errors.New("cannot read latest block")
	}
	return Block{Number: uint64(*h.Number), Timestamp: uint64(*h.Timestamp), Hash: h.Hash}, nil
}

func CallAt(ctx context.Context, source Caller, chainID int, hash common.Hash, target common.Address, data []byte) ([]byte, error) {
	if hash == (common.Hash{}) || target == (common.Address{}) {
		return nil, errors.New("invalid block or contract")
	}
	var raw hexutil.Bytes
	msg := map[string]string{"to": target.Hex(), "data": hexutil.Encode(data)}
	if err := source.Call(ctx, chainID, "eth_call", &raw, msg, ethrpc.BlockNumberOrHashWithHash(hash, true)); err != nil {
		return nil, errors.New("cannot read contract at canonical block")
	}
	return raw, nil
}
