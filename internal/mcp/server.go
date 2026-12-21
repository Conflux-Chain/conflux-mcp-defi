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
	return newHandler(assetService, nil)
}

func NewHandlerWithTransfer(assetService *service.AssetService, transferService *service.TransferService) http.Handler {
	return newHandler(assetService, transferService)
}

func newHandler(assetService *service.AssetService, transferService *service.TransferService) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "conflux-defi-mcp", Version: "dev"}, nil)
	registerTools(server, assetService, transferService)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}

func registerTools(server *mcp.Server, assetService *service.AssetService, transferService *service.TransferService) {
	registerAssetTools(server, assetService)
	registerTransferTools(server, transferService)
}
