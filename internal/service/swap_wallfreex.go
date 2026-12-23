package service

import (
	"context"
	"errors"
	"fmt"
	"slices"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
)

func quoteWallFreeX(ctx context.Context, client *wallfreex.Client, req wallfreex.Request, block infrarpc.Block, parts []wallfreex.Allocation, candidateErr error) ([]wallfreex.Route, []SwapWarning, error) {
	if !client.Ready(req.ChainID) {
		return nil, nil, errors.New("WallFreeX network not verified")
	}
	if candidateErr == nil {
		routes, err := client.QuoteAt(ctx, req, block, parts)
		if err == nil {
			return routes, nil, nil
		}
		candidateErr = err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	routes, err := localWallFreeX(ctx, client, req, block)
	if err != nil {
		return nil, nil, fmt.Errorf("%s. WallFreeX single-path fallback failed: %w", candidateErr, err)
	}
	return routes, []SwapWarning{{Type: "route_fallback", Message: fmt.Sprintf("%s. Using a verified WallFreeX single path. A split could offer a better price.", candidateErr)}}, nil
}

func localWallFreeX(ctx context.Context, c *wallfreex.Client, req wallfreex.Request, b infrarpc.Block) ([]wallfreex.Route, error) {
	d, err := wallfreex.DeploymentFor(req.ChainID)
	if err != nil {
		return nil, err
	}
	paths, err := c.Discover(ctx, req.ChainID, b, swapPaths(req.In, req.Out, d.Candidates))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, errors.New("no WallFreeX route on the selected network")
	}
	amounts, err := c.QuotePaths(ctx, req, b, paths)
	if err != nil {
		return nil, err
	}
	var order []int
	for i, v := range amounts {
		if v != nil {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(i, j int) int {
		if req.ExactIn {
			return amounts[j].Cmp(amounts[i])
		}
		return amounts[i].Cmp(amounts[j])
	})
	for _, i := range order {
		routes, err := c.QuoteAt(ctx, req, b, []wallfreex.Allocation{{Hops: paths[i], Fixed: req.Fixed}})
		if errors.Is(err, wallfreex.ErrLiquidity) {
			continue
		}
		if err != nil {
			return nil, err
		}
		got := routes[0].AmountOut
		if !req.ExactIn {
			got = routes[0].AmountIn
		}
		if got.Cmp(amounts[i]) != 0 {
			return nil, errors.New("inconsistent WallFreeX quote")
		}
		return routes, nil
	}
	return nil, wallfreex.ErrLiquidity
}
