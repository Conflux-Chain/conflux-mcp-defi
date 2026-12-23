package wallfreex

import (
	"context"
	"errors"
	"math/big"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

type Route struct {
	Hops                []Hop
	AmountIn, AmountOut *big.Int
	SqrtPricesX96       []*big.Int
}

var ErrLiquidity = errors.New("insufficient WallFreeX liquidity for the full amount")

// Each address is 20 bytes and each fee is an unsigned 24-bit integer.
// The exact-output ABI walks the route backwards.
func encodePath(hops []Hop, exactIn bool) []byte {
	path := make([]byte, 0, 20+23*len(hops))
	for i := range hops {
		h := hops[i]
		if !exactIn {
			h = hops[len(hops)-1-i]
			h.In, h.Out = h.Out, h.In
		}
		if i == 0 {
			path = append(path, h.In[:]...)
		}
		path = append(path, byte(h.Fee>>16), byte(h.Fee>>8), byte(h.Fee))
		path = append(path, h.Out[:]...)
	}
	return path
}

// QuotePaths prices full-size alternatives for ranking. An individual revert
// eliminates only that path. A failed batch invalidates the entire ranking.
func (c *Client) QuotePaths(ctx context.Context, req Request, b infrarpc.Block, paths [][]Hop) ([]*big.Int, error) {
	parts := make([]Allocation, len(paths))
	for i, hops := range paths {
		parts[i] = Allocation{hops, req.Fixed}
	}
	return c.prices(ctx, req.ChainID, b, parts, req.ExactIn)
}

func (c *Client) prices(ctx context.Context, id int, b infrarpc.Block, parts []Allocation, exactIn bool) ([]*big.Int, error) {
	d, err := DeploymentFor(id)
	if err != nil {
		return nil, err
	}
	method := "quoteExactInput"
	if !exactIn {
		method = "quoteExactOutput"
	}
	calls := make([]infrarpc.Call3, len(parts))
	for i, p := range parts {
		if !positive(p.Fixed) || len(p.Hops) == 0 {
			return nil, errRoute
		}
		data, err := views.Pack(method, encodePath(p.Hops, exactIn), p.Fixed)
		if err != nil {
			return nil, errRoute
		}
		calls[i] = infrarpc.Call3{Target: d.Quoter, AllowFailure: true, CallData: data}
	}
	results, err := c.batch(ctx, id, b, calls, 24)
	if err != nil {
		return nil, err
	}
	amounts := make([]*big.Int, len(parts))
	for i, r := range results {
		if !r.Success {
			continue
		}
		if len(r.ReturnData) != 32 {
			return nil, errors.New("invalid WallFreeX Quoter response")
		}
		n := new(big.Int).SetBytes(r.ReturnData)
		if positive(n) {
			amounts[i] = n
		}
	}
	return amounts, nil
}

// QuoteAt verifies all pools before reading any pool supplied by the routing API.
func (c *Client) QuoteAt(ctx context.Context, req Request, b infrarpc.Block, parts []Allocation) ([]Route, error) {
	if !validParts(req, parts) {
		return nil, errRoute
	}
	var keys []poolKey
	for _, p := range parts {
		for _, h := range p.Hops {
			keys = append(keys, key(h.In, h.Out, h.Fee))
		}
	}
	found, err := c.pools(ctx, req.ChainID, b, keys)
	if err != nil {
		return nil, err
	}
	var calls []infrarpc.Call3
	routes := make([]Route, len(parts))
	for i, p := range parts {
		routes[i] = Route{Hops: p.Hops}
		for _, h := range p.Hops {
			if found[key(h.In, h.Out, h.Fee)] != h.Pool {
				return nil, errors.New("WallFreeX pool does not match Factory")
			}
			calls = append(calls, infrarpc.Call3{Target: h.Pool, CallData: views.Methods["slot0"].ID})
		}
	}
	slots, err := c.batch(ctx, req.ChainID, b, calls, 96)
	if err != nil {
		return nil, err
	}
	for i, p := range parts {
		for range p.Hops {
			r := slots[0]
			slots = slots[1:]
			if !r.Success || len(r.ReturnData) != 224 {
				return nil, errors.New("invalid WallFreeX pool state")
			}
			price := new(big.Int).SetBytes(r.ReturnData[:32])
			if !positive(price) || price.BitLen() > 160 || new(big.Int).SetBytes(r.ReturnData[192:]).Cmp(big.NewInt(1)) != 0 {
				return nil, ErrLiquidity
			}
			routes[i].SqrtPricesX96 = append(routes[i].SqrtPricesX96, price)
		}
	}
	if req.ExactIn {
		if err := c.exactInputs(ctx, req.ChainID, b, parts, routes); err != nil {
			return nil, err
		}
	} else {
		inputs, err := c.prices(ctx, req.ChainID, b, parts, false)
		if err != nil {
			return nil, err
		}
		for i, input := range inputs {
			if input == nil {
				return nil, ErrLiquidity
			}
			routes[i].AmountIn = input
			routes[i].AmountOut = parts[i].Fixed
		}
	}
	return routes, nil
}

// Price each hop at the previous hop's actual output. The V3 exact-input
// Quoter alone cannot tell whether it consumed the entire input.
func (c *Client) exactInputs(ctx context.Context, id int, b infrarpc.Block, parts []Allocation, routes []Route) error {
	var checks []Allocation
	var spent []*big.Int
	for i, p := range parts {
		routes[i].AmountIn = p.Fixed
		routes[i].AmountOut = p.Fixed
	}
	for depth := 0; ; depth++ {
		var batch []Allocation
		var indices []int
		for i, p := range parts {
			if depth >= len(p.Hops) {
				continue
			}
			batch = append(batch, Allocation{p.Hops[depth : depth+1], routes[i].AmountOut})
			indices = append(indices, i)
		}
		if len(batch) == 0 {
			break
		}
		amounts, err := c.prices(ctx, id, b, batch, true)
		if err != nil {
			return err
		}
		for j, y := range amounts {
			if y == nil {
				return ErrLiquidity
			}
			routes[indices[j]].AmountOut = y
			checks = append(checks, Allocation{batch[j].Hops, y})
			spent = append(spent, batch[j].Fixed)
		}
	}
	atY, err := c.prices(ctx, id, b, checks, false)
	if err != nil {
		return err
	}
	var next []Allocation
	var indices []int
	for i, x := range spent {
		if atY[i] == nil || atY[i].Cmp(x) > 0 {
			return ErrLiquidity
		}
		if atY[i].Cmp(x) < 0 {
			plus := new(big.Int).Add(checks[i].Fixed, big.NewInt(1))
			if plus.BitLen() > 256 {
				return ErrLiquidity
			}
			next = append(next, Allocation{checks[i].Hops, plus})
			indices = append(indices, i)
		}
	}
	if len(next) == 0 {
		return nil
	}
	atNext, err := c.prices(ctx, id, b, next, false)
	if err != nil {
		return err
	}
	for j, i := range indices {
		if !fullInput(spent[i], atY[i], atNext[j]) {
			return ErrLiquidity
		}
	}
	return nil
}

func fullInput(x, atY, atNext *big.Int) bool {
	return positive(x) && positive(atY) && (atY.Cmp(x) == 0 || atY.Cmp(x) < 0 && positive(atNext) && atNext.Cmp(x) > 0)
}
