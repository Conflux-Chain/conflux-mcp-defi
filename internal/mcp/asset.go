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
		Description: "Get on-chain CFX and standard PoS pool balances, indexed ERC-20 holdings and USDT estimates for chainId 1030 or 71 and one 0x address. walletTotalQuote covers wallet assets only. totalQuote also includes protocolAssets (principal and claimable rewards). Check valuationStatus for missing prices. Block information applies to CFX and PoS only. Unlisted tokens have isWhitelisted=false.",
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
		ctx, cancel := context.WithTimeout(ctx, toolRPCTimeout)
		defer cancel()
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
			res.Content = []mcp.Content{&mcp.TextContent{Text: "Pass chainId 1030 or 71 and one valid 0x EVM address. Retry if complete CFX, PoS pool or Scan balances cannot be verified."}}
		}
		return result, nil
	}
}
