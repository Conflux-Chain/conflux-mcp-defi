package mcp

import (
	"context"
	"net/http"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

// Leave room for the MCP response before the HTTP server's 30-second write timeout.
const toolRPCTimeout = 25 * time.Second

func NewHandler(assetServices ...*service.AssetService) http.Handler {
	var assetService *service.AssetService
	if len(assetServices) > 0 {
		assetService = assetServices[0]
	}
	return NewHandlerWithServices(assetService, nil, nil, nil, nil)
}

func NewHandlerWithTransfer(assetService *service.AssetService, transferService *service.TransferService) http.Handler {
	return NewHandlerWithTransferAndApproval(assetService, transferService, nil)
}

func NewHandlerWithTransferAndApproval(assetService *service.AssetService, transferService *service.TransferService, approvalService *service.ApprovalService) http.Handler {
	return NewHandlerWithServices(assetService, transferService, approvalService, nil, nil)
}

func NewHandlerWithServices(assets *service.AssetService, transfers *service.TransferService, approvals *service.ApprovalService, swaps *service.SwapService, transactions *service.TransactionService) http.Handler {
	return NewHandlerWithPoS(assets, transfers, approvals, swaps, transactions, nil)
}

func NewHandlerWithPoS(assets *service.AssetService, transfers *service.TransferService, approvals *service.ApprovalService, swaps *service.SwapService, transactions *service.TransactionService, pools *service.PoSService) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "conflux-defi-mcp", Version: "dev"}, nil)
	registerAssetTools(server, assets)
	if pools != nil {
		registerPoSTools(server, pools)
	}
	registerTransferTools(server, transfers)
	registerApprovalTools(server, approvals)
	if swaps != nil {
		registerSwapTools(server, swaps)
	}
	if transactions != nil {
		registerTransactionStatusTool(server, transactions)
	} else if transfers != nil {
		registerTransactionStatusTool(server, transfers)
	}
	if transfers != nil || approvals != nil {
		server.AddReceivingMiddleware(transferErrors)
	}
	server.AddReceivingMiddleware(inputErrors)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}

func chainSchema[T any]() *jsonschema.Schema {
	schema, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err)
	}
	schema.Properties["chainId"].Enum = []any{service.MainnetChainID, service.TestnetChainID}
	return schema
}

// These services replace RPC errors with public messages. Distinguish them
// from SDK validation errors, which can echo arbitrary input keys and values.
type serviceToolError struct{ error }

func serviceResult[T any](out T, err error) (*mcp.CallToolResult, T, error) {
	if err != nil {
		return nil, out, serviceToolError{err}
	}
	return nil, out, nil
}

func inputErrors(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, req)
		call, ok := req.(*mcp.CallToolRequest)
		res, isToolResult := result.(*mcp.CallToolResult)
		if err != nil || !ok || !isToolResult || !res.IsError {
			return result, err
		}
		if _, public := res.GetError().(serviceToolError); public {
			return result, nil
		}
		var hint string
		switch call.Params.Name {
		case listPoSPoolsTool:
			hint = "Pass only chainId 1030 or 71."
		case posPositionsTool:
			hint = "Pass chainId 1030 or 71, a nonzero 0x wallet address and optionally one standard pool address."
		case preparePoSTool:
			hint = "Pass only chainId 1030 or 71, nonzero from and pool addresses, and action. For stake, unstake or withdraw_principal set amount to a positive decimal Drip string or all. For claim_rewards omit amount."
		case quoteSwapTool:
			hint = "Pass chainId 1030 or 71, tokenIn and tokenOut (CFX or 0x addresses), exactly one positive decimal string amountIn or amountOut, and optional dex (swappi, wallfreex or all)."
		case prepareSwapTool:
			hint = "Pass only chainId 1030 or 71, a valid from address, the unchanged quote with quote.dex swappi or wallfreex, and integer slippageBps from 0 to 5000."
		case transactionStatusTool:
			hint = "Pass chainId 1030 or 71 and txHash as a 0x-prefixed 32-byte transaction hash."
		default:
			return result, nil
		}
		res.Content = []mcp.Content{&mcp.TextContent{Text: hint}}
		return result, nil
	}
}
