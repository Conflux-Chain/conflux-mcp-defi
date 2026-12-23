package swappi

import (
	"context"
	"errors"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

func mustABI(def string) abi.ABI {
	parsed, err := abi.JSON(strings.NewReader(def))
	if err != nil {
		panic(err)
	}
	return parsed
}

var viewABI = mustABI(`[
	{"type":"function","name":"factory","inputs":[],"outputs":[{"type":"address"}]},
	{"type":"function","name":"WETH","inputs":[],"outputs":[{"type":"address"}]},
	{"type":"function","name":"getPair","inputs":[{"type":"address"},{"type":"address"}],"outputs":[{"type":"address"}]},
	{"type":"function","name":"getReserves","inputs":[],"outputs":[{"type":"uint112"},{"type":"uint112"},{"type":"uint32"}]}
]`)

func (c *Client) getPairs(ctx context.Context, chainID int, d Deployment, hash common.Hash, keys []poolKey) (map[poolKey]common.Address, error) {
	calls := make([]infrarpc.Call3, len(keys))
	for i, k := range keys {
		data, err := viewABI.Pack("getPair", k.token0, k.token1)
		if err != nil {
			return nil, errors.New("cannot encode Swappi pair lookup")
		}
		calls[i] = infrarpc.Call3{Target: d.Factory, CallData: data}
	}
	results, err := infrarpc.Aggregate3(ctx, c.source, chainID, hash, d.Multicall3, calls)
	if err != nil {
		return nil, err
	}
	found := make(map[poolKey]common.Address, len(keys))
	for i, r := range results {
		addr := common.BytesToAddress(r.ReturnData)
		if !r.Success || len(r.ReturnData) != 32 || common.BytesToHash(r.ReturnData) != common.BytesToHash(addr[:]) {
			return nil, errors.New("invalid Swappi pair address")
		}
		if addr != (common.Address{}) {
			found[keys[i]] = addr
		}
	}
	return found, nil
}

func (c *Client) getReserves(ctx context.Context, chainID int, d Deployment, hash common.Hash, pairs []Pair) error {
	calls := make([]infrarpc.Call3, len(pairs))
	for i, p := range pairs {
		calls[i] = infrarpc.Call3{Target: p.Address, CallData: viewABI.Methods["getReserves"].ID}
	}
	results, err := infrarpc.Aggregate3(ctx, c.source, chainID, hash, d.Multicall3, calls)
	if err != nil {
		return err
	}
	var invalid []Pair
	for i, r := range results {
		if !r.Success || !pairs[i].decodeReserves(r.ReturnData) {
			invalid = append(invalid, pairs[i])
		}
	}
	if len(invalid) != 0 {
		c.invalidatePairs(chainID, d.Factory, invalid)
		return errors.New("invalid Swappi reserve data")
	}
	return nil
}

func (p *Pair) decodeReserves(data []byte) bool {
	if len(data) != 96 {
		return false
	}
	values, err := viewABI.Unpack("getReserves", data)
	if err != nil {
		return false
	}
	p.Reserve0, p.Reserve1 = values[0].(*big.Int), values[1].(*big.Int)
	// go-ethereum decodes uint112 as an unconstrained *big.Int.
	return p.Reserve0.BitLen() <= 112 && p.Reserve1.BitLen() <= 112
}
