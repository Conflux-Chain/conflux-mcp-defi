package mcp

import (
	"context"
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

const (
	listPoSPoolsTool = "list_pos_pools"
	posPositionsTool = "get_pos_pool_positions"
	preparePoSTool   = "prepare_pos_pool_transaction"
)

type poolListInput struct {
	ChainID int `json:"chainId" jsonschema:"Conflux eSpace mainnet (1030) or testnet (71)"`
}

type positionsInput struct {
	ChainID int    `json:"chainId"`
	Address string `json:"address" jsonschema:"Wallet address on eSpace"`
	Pool    string `json:"pool,omitempty" jsonschema:"Standard pool address from list_pos_pools. Omit for all standard pools"`
}

type preparePoSInput struct {
	ChainID int    `json:"chainId"`
	From    string `json:"from" jsonschema:"Wallet address on eSpace"`
	Pool    string `json:"pool" jsonschema:"One standard pool address from list_pos_pools"`
	Action  string `json:"action"`
	Amount  string `json:"amount,omitempty" jsonschema:"Positive whole-vote amount in Drip as a decimal string or all. Omit for claim_rewards"`
}

func posSchema[T any]() *jsonschema.Schema {
	s := chainSchema[T]()
	for _, key := range []string{"from", "address", "pool"} {
		if prop := s.Properties[key]; prop != nil {
			prop.Pattern = "^0x[0-9a-fA-F]{40}$"
			prop.Not = &jsonschema.Schema{Enum: []any{common.Address{}.Hex()}}
		}
	}
	return s
}

func preparePoSSchema() *jsonschema.Schema {
	s := posSchema[preparePoSInput]()
	s.Properties["amount"].Pattern = "^(all|0*[1-9][0-9]{0,77})$"
	s.Properties["action"].Enum = []any{"stake", "unstake", "withdraw_principal", "claim_rewards"}
	// Test presence before decoding. Even an explicit null is forbidden for claims.
	s.OneOf = []*jsonschema.Schema{
		{Properties: map[string]*jsonschema.Schema{"action": {Enum: []any{"stake", "unstake", "withdraw_principal"}}}, Required: []string{"amount"}},
		{Properties: map[string]*jsonschema.Schema{"action": {Enum: []any{"claim_rewards"}}}, Not: &jsonschema.Schema{Required: []string{"amount"}}},
	}
	return s
}

func registerPoSTools(server *mcp.Server, pools *service.PoSService) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        listPoSPoolsTool,
		Description: "List allowlisted eSpace pools on chainId 1030 or 71. Liquid pools are for listing only. Listing is no safety guarantee. Rates and fees are percentages, null if unverified. Check APR/APY and fee basis before comparing. Different or unknown bases cannot establish which pool pays more.",
		InputSchema: chainSchema[poolListInput](),
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in poolListInput) (*mcp.CallToolResult, service.PoolList, error) {
		ctx, cancel := context.WithTimeout(ctx, toolRPCTimeout)
		defer cancel()
		return serviceResult(pools.ListPoSPools(ctx, in.ChainID))
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        posPositionsTool,
		Description: "Get the wallet's standard PoS positions on eSpace (1030 or 71), optionally for one pool. Principal, claimable rewards and limits are in Drip. Limits overlap principal. Unlocked funds may exceed the pool's current payment capacity.",
		InputSchema: posSchema[positionsInput](),
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in positionsInput) (*mcp.CallToolResult, service.Positions, error) {
		owner, err := parseEVMAddress(in.Address)
		if err != nil || owner == (common.Address{}) {
			return nil, service.Positions{}, errors.New("invalid wallet address")
		}
		var pool *common.Address
		if in.Pool != "" {
			address, err := parseEVMAddress(in.Pool)
			if err != nil {
				return nil, service.Positions{}, err
			}
			pool = &address
		}
		ctx, cancel := context.WithTimeout(ctx, toolRPCTimeout)
		defer cancel()
		return serviceResult(pools.GetPoSPoolPositions(ctx, in.ChainID, owner, pool))
	})
	mcp.AddTool(server, &mcp.Tool{
		Name:        preparePoSTool,
		Description: "Prepare one unsigned eSpace standard pool request (1030 or 71). For stake, unstake or withdraw_principal use a positive decimal Drip string in whole votes (1,000 CFX per vote) or all for the current maximum. Unstake queues principal. Unlock time is estimated and withdrawal is separate. For claim_rewards omit amount to collect all rewards at execution. Check actual changes and network fee with get_transaction_status. Never signs or broadcasts.",
		InputSchema: preparePoSSchema(),
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in preparePoSInput) (*mcp.CallToolResult, service.PoSPreparation, error) {
		from, err := parseEVMAddress(in.From)
		if err != nil {
			return nil, service.PoSPreparation{}, err
		}
		pool, err := parseEVMAddress(in.Pool)
		if err != nil {
			return nil, service.PoSPreparation{}, err
		}
		ctx, cancel := context.WithTimeout(ctx, toolRPCTimeout)
		defer cancel()
		return serviceResult(pools.PreparePoSPoolTransaction(ctx, in.ChainID, from, pool, in.Action, in.Amount))
	})
}
