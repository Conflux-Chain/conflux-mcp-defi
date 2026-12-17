package mcp

import (
	"context"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

type whitelistInput struct {
	ChainID int `json:"chainId" jsonschema:"Conflux eSpace mainnet (1030) or testnet (71)"`
}

type whitelistOutput struct {
	ChainID int             `json:"chainId"`
	Tokens  []service.Token `json:"tokens"`
}

func registerTokenWhitelistTools(server *mcp.Server) {
	schema, err := jsonschema.For[whitelistInput](nil)
	if err != nil {
		panic(err)
	}
	schema.Properties["chainId"].Enum = []any{service.MainnetChainID, service.TestnetChainID}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_whitelisted_tokens",
		Description: "List all ERC-20 tokens on the DeFi MCP whitelist for Conflux eSpace. Pass chainId 1030 (mainnet) or 71 (testnet). Filter locally by name, symbol or address. Symbols may repeat. Identify tokens by chainId and address.",
		InputSchema: schema,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, listWhitelistedTokens)
}

func listWhitelistedTokens(_ context.Context, _ *mcp.CallToolRequest, in whitelistInput) (*mcp.CallToolResult, whitelistOutput, error) {
	tokens, err := service.ListWhitelistedTokens(in.ChainID)
	if err != nil {
		return nil, whitelistOutput{}, err
	}
	return nil, whitelistOutput{ChainID: in.ChainID, Tokens: tokens}, nil
}
