package pospool

import (
	"context"
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

type Rate struct {
	Annual, Share *big.Int
	MappedBridge  common.Address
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
	var decode []func(*big.Int)
	values := make([]Rate, len(pools))
	for i, p := range pools {
		rate := &values[i]
		add := func(sig string, accept func(*big.Int)) {
			calls = append(calls, rpc.Call3{Target: p.Address, AllowFailure: true, CallData: callData(sig)})
			decode = append(decode, accept)
		}
		bridge := func(v *big.Int) {
			if v.BitLen() <= 160 {
				rate.MappedBridge = common.BigToAddress(v)
			}
		}
		switch {
		case p.Type == Standard:
			add("poolAPY()", func(v *big.Int) { rate.Annual = v })
			sig := "userShareRatio()"
			if id == 71 && p.Address == common.HexToAddress(test5Pool) {
				sig = "_userShareRatio()"
			}
			add(sig, func(v *big.Int) { rate.Share = v })
		case p.Address == common.HexToAddress(nucleonPool):
			add("getBridge()", bridge)
		case p.Address == common.HexToAddress(shuiPool):
			add("poolAPY()", func(v *big.Int) {
				// SHUI also returns 1000 before its initial block has been set.
				if v.Cmp(big.NewInt(1000)) != 0 {
					rate.Annual = v
				}
			})
			add("mappedsCFXBridge()", bridge)
		}
	}
	results, err := rpc.Aggregate3(ctx, c.source, id, b.Hash, multicall, calls)
	if err != nil {
		return nil
	}
	for i, r := range results {
		if r.Success && len(r.ReturnData) == 32 {
			decode[i](new(big.Int).SetBytes(r.ReturnData))
		}
	}
	rates := make(map[common.Address]Rate)
	for i, p := range pools {
		rates[p.Address] = values[i]
	}
	return rates
}
