package wallfreex

import (
	"context"
	"errors"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

var views = mustABI(`[
{"type":"function","name":"getPool","inputs":[{"type":"address"},{"type":"address"},{"type":"uint24"}]},
{"type":"function","name":"slot0","inputs":[]},
{"type":"function","name":"quoteExactInput","inputs":[{"type":"bytes"},{"type":"uint256"}]},
{"type":"function","name":"quoteExactOutput","inputs":[{"type":"bytes"},{"type":"uint256"}]}
]`)

func mustABI(def string) abi.ABI {
	a, err := abi.JSON(strings.NewReader(def))
	if err != nil {
		panic(err)
	}
	return a
}

func (c *Client) batch(ctx context.Context, id int, block infrarpc.Block, calls []infrarpc.Call3, size int) ([]infrarpc.Result3, error) {
	if !c.Ready(id) {
		return nil, errors.New("WallFreeX network not verified")
	}
	d, _ := DeploymentFor(id)
	var out []infrarpc.Result3
	for len(calls) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n := min(len(calls), size)
		results, err := infrarpc.Aggregate3(ctx, c.source, id, block.Hash, d.Multicall3, calls[:n])
		if err != nil {
			return nil, err
		}
		out = append(out, results...)
		calls = calls[n:]
	}
	return out, nil
}

type poolKey struct {
	a, b common.Address
	fee  uint32
}

func key(a, b common.Address, fee uint32) poolKey {
	if a.Cmp(b) > 0 {
		a, b = b, a
	}
	return poolKey{a, b, fee}
}

func (c *Client) pools(ctx context.Context, id int, block infrarpc.Block, keys []poolKey) (map[poolKey]common.Address, error) {
	d, err := DeploymentFor(id)
	if err != nil {
		return nil, err
	}
	found := make(map[poolKey]common.Address)
	var unique []poolKey
	var calls []infrarpc.Call3
	for _, k := range keys {
		if _, exists := found[k]; exists {
			continue
		}
		found[k] = common.Address{}
		unique = append(unique, k)
		data, err := views.Pack("getPool", k.a, k.b, big.NewInt(int64(k.fee)))
		if err != nil {
			return nil, errRoute
		}
		calls = append(calls, infrarpc.Call3{Target: d.Factory, CallData: data})
	}
	results, err := c.batch(ctx, id, block, calls, 128)
	if err != nil {
		return nil, err
	}
	seen := map[common.Address]bool{}
	for i, r := range results {
		addr := common.BytesToAddress(r.ReturnData)
		if !r.Success || len(r.ReturnData) != 32 || common.BytesToHash(r.ReturnData) != common.BytesToHash(addr[:]) || seen[addr] {
			return nil, errors.New("invalid WallFreeX Factory response")
		}
		if addr != (common.Address{}) {
			seen[addr] = true
			found[unique[i]] = addr
		}
	}
	return found, nil
}

// Discover expands local token paths only after removing fee tiers with no pool.
func (c *Client) Discover(ctx context.Context, id int, block infrarpc.Block, paths [][]common.Address) ([][]Hop, error) {
	fees := []uint32{500, 3000, 10000}
	var keys []poolKey
	for _, path := range paths {
		for i := 1; i < len(path); i++ {
			for _, fee := range fees {
				keys = append(keys, key(path[i-1], path[i], fee))
			}
		}
	}
	found, err := c.pools(ctx, id, block, keys)
	if err != nil {
		return nil, err
	}
	var routes [][]Hop
	for _, path := range paths {
		options := [][]Hop{nil}
		for i := 1; i < len(path); i++ {
			a, b := path[i-1], path[i]
			var next [][]Hop
			for _, fee := range fees {
				addr := found[key(a, b, fee)]
				if addr == (common.Address{}) {
					continue
				}
				for _, prefix := range options {
					next = append(next, append(prefix[:len(prefix):len(prefix)], Hop{In: a, Out: b, Pool: addr, Fee: fee}))
				}
			}
			options = next
		}
		routes = append(routes, options...)
	}
	return routes, nil
}
