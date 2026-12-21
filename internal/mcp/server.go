package mcp

import (
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

func NewHandler(assetServices ...*service.AssetService) http.Handler {
	var assetService *service.AssetService
	if len(assetServices) > 0 {
		assetService = assetServices[0]
	}
	return newHandler(assetService, nil, nil)
}

func NewHandlerWithTransfer(assetService *service.AssetService, transferService *service.TransferService) http.Handler {
	return NewHandlerWithTransferAndApproval(assetService, transferService, nil)
}

func NewHandlerWithTransferAndApproval(assetService *service.AssetService, transferService *service.TransferService, approvalService *service.ApprovalService) http.Handler {
	return newHandler(assetService, transferService, approvalService)
}

func newHandler(assetService *service.AssetService, transferService *service.TransferService, approvalService *service.ApprovalService) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "conflux-defi-mcp", Version: "dev"}, nil)
	registerTools(server, assetService, transferService, approvalService)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}

func registerTools(server *mcp.Server, assetService *service.AssetService, transferService *service.TransferService, approvalService *service.ApprovalService) {
	registerAssetTools(server, assetService)
	registerTransferTools(server, transferService)
	registerApprovalTools(server, approvalService)
	if transferService != nil || approvalService != nil {
		server.AddReceivingMiddleware(transferErrors)
	}
}
