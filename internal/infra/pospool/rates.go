package pospool

import (
	"context"
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

type Rate struct {
	Annual, Share *big.Int
}

// Rates tolerates missing indicators. Position reads must never use this policy.
func (c *Client) Rates(ctx context.Context, id int, pools []Pool) map[common.Address]Rate {
	if c.checkChain(ctx, id) != nil {
		return nil
	}
	b, err := rpc.LatestBlock(ctx, c.source, id)
	if err != nil {
		return nil
	}
	var calls []rpc.Call3
	for _, p := range pools {
		if p.Type == Standard || p.Symbol == "sCFX" {
			calls = append(calls, rpc.Call3{Target: p.Address, AllowFailure: true, CallData: callData("poolAPY()")})
		}
		if p.Type == Standard {
			calls = append(calls, rpc.Call3{Target: p.Address, AllowFailure: true, CallData: callData("userShareRatio()")})
		}
	}
	results, err := rpc.Aggregate3(ctx, c.source, id, b.Hash, multicall, calls)
	if err != nil {
		return nil
	}
	next := func() *big.Int {
		r := results[0]
		results = results[1:]
		if !r.Success || len(r.ReturnData) != 32 {
			return nil
		}
		return new(big.Int).SetBytes(r.ReturnData)
	}
	rates := make(map[common.Address]Rate)
	for _, p := range pools {
		switch {
		case p.Type == Standard:
			rates[p.Address] = Rate{Annual: next(), Share: next()}
		case p.Symbol == "sCFX":
			// SHUI returns 1000 before its initial block has been set.
			if n := next(); n != nil && n.Cmp(big.NewInt(1000)) != 0 {
				rates[p.Address] = Rate{Annual: n}
			}
		}
	}
	return rates
}
