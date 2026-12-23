package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	defimcp "github.com/Conflux-Chain/conflux-mcp-defi/internal/mcp"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestTransferToolsAreDiscoverable(t *testing.T) {
	handler := defimcp.NewHandlerWithTransfer(nil, service.NewTransferService(nil))
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	tools := make(map[string]*mcp.Tool)
	for _, tool := range list.Tools {
		tools[tool.Name] = tool
	}
	for _, name := range []string{"prepare_cfx_transfer", "prepare_erc20_transfer", "get_transaction_status"} {
		if tools[name] == nil {
			t.Fatalf("missing transfer tool %q in %+v", name, list.Tools)
		}
		if tools[name].Annotations == nil || !tools[name].Annotations.ReadOnlyHint {
			t.Errorf("tool %q must be read-only", name)
		}
	}
	cfx := tools["prepare_cfx_transfer"]
	if !strings.Contains(cfx.Description, "all") || !strings.Contains(cfx.Description, "minimum unit") {
		t.Fatalf("CFX description must explain amount forms: %q", cfx.Description)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	raw, err := json.Marshal(cfx.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"chainId", "from", "to", "amount"} {
		if _, ok := schema.Properties[field]; !ok {
			t.Errorf("CFX schema missing %q: %s", field, raw)
		}
	}
}

type mcpTransferRPC struct{}

func (mcpTransferRPC) Call(_ context.Context, _ int, method string, result any, _ ...any) error {
	value, ok := result.(*string)
	if !ok {
		return errors.New("unexpected RPC result type")
	}
	switch method {
	case "eth_getBalance":
		*value = "0x186a0"
	case "eth_estimateGas":
		*value = "0x5208"
	case "eth_gasPrice":
		*value = "0x2"
	default:
		return errors.New("unexpected RPC method")
	}
	return nil
}

var _ infrarpc.Caller = mcpTransferRPC{}

func TestPrepareCFXTransferOverStreamableHTTP(t *testing.T) {
	handler := defimcp.NewHandlerWithTransfer(nil, service.NewTransferService(mcpTransferRPC{}))
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "prepare_cfx_transfer", Arguments: map[string]any{
		"chainId": 1030,
		"from":    "0x1111111111111111111111111111111111111111",
		"to":      "0x2222222222222222222222222222222222222222",
		"amount":  "1000",
	}})
	if err != nil || result.IsError || len(result.Content) != 1 {
		t.Fatalf("prepare CFX failed: %+v, %v", result, err)
	}
	block, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected text result, got %T", result.Content[0])
	}
	var payload struct {
		WalletRequest struct {
			Params []map[string]any `json:"params"`
		} `json:"walletRequest"`
	}
	if err := json.Unmarshal([]byte(block.Text), &payload); err != nil || len(payload.WalletRequest.Params) != 1 {
		t.Fatalf("unexpected wallet request: %s", block.Text)
	}
	transaction := payload.WalletRequest.Params[0]
	if transaction["value"] != "0x3e8" || transaction["gas"] != nil || transaction["nonce"] != nil {
		t.Fatalf("unexpected wallet request: %s", block.Text)
	}
}

func TestTransferErrorsRemainSanitized(t *testing.T) {
	handler := defimcp.NewHandlerWithTransfer(nil, service.NewTransferService(mcpTransferRPC{}))
	server := httptest.NewServer(handler)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "prepare_cfx_transfer", Arguments: map[string]any{
		"chainId": 1030,
		"from":    "0x1111111111111111111111111111111111111111",
		"to":      "0x2222222222222222222222222222222222222222",
		"amount":  "1.5",
	}})
	if err != nil || !result.IsError || result.StructuredContent != nil || len(result.Content) != 1 {
		t.Fatalf("expected sanitized transfer error: %+v, %v", result, err)
	}
	block, ok := result.Content[0].(*mcp.TextContent)
	if !ok || !strings.Contains(block.Text, "amount") || !strings.Contains(block.Text, "all") || strings.Contains(block.Text, "1.5") {
		t.Fatalf("unexpected transfer error text: %q", block.Text)
	}
}
