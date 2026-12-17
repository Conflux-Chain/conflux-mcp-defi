package mcp

import (
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func NewHandler() http.Handler {
	server := mcp.NewServer(&mcp.Implementation{Name: "conflux-defi-mcp", Version: "dev"}, nil)
	registerTools(server)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}

func registerTools(server *mcp.Server) {
	registerTokenWhitelistTools(server)
}
