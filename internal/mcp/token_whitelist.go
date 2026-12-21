package mcp

import (
	"context"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

const whitelistTool = "list_whitelisted_tokens"

type whitelistInput struct {
	ChainID int `json:"chainId" jsonschema:"Conflux eSpace mainnet (1030) or testnet (71)"`
}

type whitelistOutput struct {
	ChainID int             `json:"chainId"`
	Tokens  []service.Token `json:"tokens"`
}

func registerTokenWhitelistTools(server *mcp.Server, assetService *service.AssetService) {
	schema, err := jsonschema.For[whitelistInput](nil)
	if err != nil {
		panic(err)
	}
	schema.Properties["chainId"].Enum = []any{service.MainnetChainID, service.TestnetChainID}
	handler := listWhitelistedTokens
	if assetService != nil {
		handler = func(_ context.Context, _ *mcp.CallToolRequest, in whitelistInput) (*mcp.CallToolResult, whitelistOutput, error) {
			tokens, err := assetService.ListWhitelistedTokens(in.ChainID)
			if err != nil {
				return nil, whitelistOutput{}, err
			}
			return nil, whitelistOutput{ChainID: in.ChainID, Tokens: tokens}, nil
		}
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        whitelistTool,
		Description: "List all ERC-20 tokens on the DeFi MCP whitelist for Conflux eSpace. Pass chainId 1030 (mainnet) or 71 (testnet). Filter locally by name, symbol or address. Symbols may repeat. Identify tokens by chainId and address.",
		InputSchema: schema,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, handler)
	server.AddReceivingMiddleware(whitelistErrors)
}

// This static lookup can fail only on invalid arguments. Keep SDK validation
// but avoid echoing caller input or Go reflection details to the client.
func whitelistErrors(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, req)
		call, ok := req.(*mcp.CallToolRequest)
		if err != nil || !ok || call.Params.Name != whitelistTool {
			return result, err
		}
		if res, ok := result.(*mcp.CallToolResult); ok && res.IsError {
			res.Content = []mcp.Content{&mcp.TextContent{Text: "Pass only chainId as an integer, 1030 (mainnet) or 71 (testnet)."}}
		}
		return result, nil
	}
}

func listWhitelistedTokens(_ context.Context, _ *mcp.CallToolRequest, in whitelistInput) (*mcp.CallToolResult, whitelistOutput, error) {
	tokens, err := service.ListWhitelistedTokens(in.ChainID)
	if err != nil {
		return nil, whitelistOutput{}, err
	}
	return nil, whitelistOutput{ChainID: in.ChainID, Tokens: tokens}, nil
}
