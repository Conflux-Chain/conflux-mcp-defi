package mcp

import (
	"context"
	"errors"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

const assetOverviewTool = "get_asset_overview"

type assetOverviewInput struct {
	ChainID int    `json:"chainId" jsonschema:"Conflux eSpace mainnet (1030) or testnet (71)"`
	Address string `json:"address" jsonschema:"20-byte eSpace EVM address with 0x prefix"`
}

func registerAssetTools(server *mcp.Server, assetService *service.AssetService) {
	registerTokenWhitelistTools(server, assetService)
	registerAssetOverviewTool(server, assetService)
}

func registerAssetOverviewTool(server *mcp.Server, assetService *service.AssetService) {
	schema, err := jsonschema.For[assetOverviewInput](nil)
	if err != nil {
		panic(err)
	}
	schema.Properties["chainId"].Enum = []any{service.MainnetChainID, service.TestnetChainID}
	mcp.AddTool(server, &mcp.Tool{
		Name:        assetOverviewTool,
		Description: "Get indexed CFX and ERC-20 assets held by an address on Conflux eSpace. Pass chainId 1030 (mainnet) or 71 (testnet) and one 0x EVM address. Balances and estimates use USDT as the quote currency. Unlisted tokens are identified with isWhitelisted=false.",
		InputSchema: schema,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, getAssetOverview(assetService))
	server.AddReceivingMiddleware(assetOverviewErrors)
}

func getAssetOverview(assetService *service.AssetService) func(context.Context, *mcp.CallToolRequest, assetOverviewInput) (*mcp.CallToolResult, service.AssetOverview, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in assetOverviewInput) (*mcp.CallToolResult, service.AssetOverview, error) {
		if assetService == nil {
			return nil, service.AssetOverview{}, errors.New("asset overview unavailable")
		}
		output, err := assetService.GetAssetOverview(ctx, in.ChainID, in.Address)
		if err != nil {
			return nil, service.AssetOverview{}, err
		}
		return nil, output, nil
	}
}

func assetOverviewErrors(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, req)
		call, ok := req.(*mcp.CallToolRequest)
		if err != nil || !ok || call.Params.Name != assetOverviewTool {
			return result, err
		}
		if res, ok := result.(*mcp.CallToolResult); ok && res.IsError {
			res.Content = []mcp.Content{&mcp.TextContent{Text: "Pass chainId 1030 or 71 and one valid 0x EVM address. Asset data is temporarily unavailable if Scan cannot be reached."}}
		}
		return result, nil
	}
}
