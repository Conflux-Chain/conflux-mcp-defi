package mcp

import (
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

func NewHandler(assetServices ...*service.AssetService) http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "conflux-defi-mcp", Version: "dev"}, nil)
	var assetService *service.AssetService
	if len(assetServices) > 0 {
		assetService = assetServices[0]
	}
	registerTools(server, assetService)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}

func registerTools(server *mcp.Server, assetService *service.AssetService) {
	registerAssetTools(server, assetService)
}
