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
	return readBlock(ctx, source, chainID, "latest")
}

func BlockAt(ctx context.Context, source Caller, chainID int, number uint64) (Block, error) {
	b, err := readBlock(ctx, source, chainID, hexutil.EncodeUint64(number))
	if err != nil || b.Number != number {
		return Block{}, errors.New("cannot verify block at requested height")
	}
	return b, nil
}

func readBlock(ctx context.Context, source Caller, chainID int, tag string) (Block, error) {
	var h struct {
		Number, Timestamp *hexutil.Uint64
		Hash              common.Hash
	}
	if err := source.Call(ctx, chainID, "eth_getBlockByNumber", &h, tag, false); err != nil || h.Number == nil || h.Timestamp == nil || h.Hash == (common.Hash{}) {
		return Block{}, errors.New("cannot read block header")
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
