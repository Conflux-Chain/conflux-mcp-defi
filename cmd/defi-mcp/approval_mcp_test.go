package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	defimcp "github.com/Conflux-Chain/conflux-mcp-defi/internal/mcp"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type mcpApprovalRPC struct{}

func (mcpApprovalRPC) Call(_ context.Context, _ int, method string, result any, args ...any) error {
	value, ok := result.(*string)
	if !ok {
		return errors.New("unexpected RPC result type")
	}
	switch method {
	case "eth_getCode":
		*value = "0x6000"
	case "eth_call":
		payload, err := json.Marshal(args[0])
		var tx struct{ Data string }
		if err != nil || json.Unmarshal(payload, &tx) != nil || len(tx.Data) < 10 {
			return errors.New("invalid eth_call")
		}
		switch tx.Data[:10] {
		case "0x70a08231", "0xdd62ed3e":
			*value = "0x" + strings.Repeat("00", 31) + "2a"
		case "0xa9059cbb", "0x095ea7b3":
			*value = "0x" + strings.Repeat("00", 31) + "01"
		default:
			return errors.New("unexpected eth_call")
		}
	case "eth_estimateGas":
		*value = "0x5208"
	case "eth_gasPrice":
		*value = "0x2"
	case "eth_getBalance":
		*value = "0x100000"
	default:
		return errors.New("unexpected RPC method")
	}
	return nil
}

func approvalMCPClient(t *testing.T) (*mcp.ClientSession, context.Context, func()) {
	t.Helper()
	handler := defimcp.NewHandlerWithTransferAndApproval(nil, nil, service.NewApprovalService(mcpApprovalRPC{}))
	server := httptest.NewServer(handler)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	if err != nil {
		cancel()
		server.Close()
		t.Fatal(err)
	}
	return session, ctx, func() {
		_ = session.Close()
		cancel()
		server.Close()
	}
}

func TestApprovalToolsAreDiscoverable(t *testing.T) {
	session, ctx, cleanup := approvalMCPClient(t)
	defer cleanup()
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	tools := make(map[string]*mcp.Tool)
	for _, tool := range list.Tools {
		tools[tool.Name] = tool
	}
	for _, name := range []string{"get_erc20_allowance", "prepare_erc20_approval"} {
		tool := tools[name]
		if tool == nil {
			t.Fatalf("missing approval tool %q", name)
		}
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("tool %q must be read-only", name)
		}
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
			Required   []string                   `json:"required"`
		}
		raw, err := json.Marshal(tool.InputSchema)
		if err != nil || json.Unmarshal(raw, &schema) != nil {
			t.Fatalf("invalid %q schema: %s", name, raw)
		}
		fields := []string{"chainId", "owner", "token", "spender"}
		if name == "prepare_erc20_approval" {
			fields = append(fields, "amount")
		}
		for _, field := range fields {
			if _, ok := schema.Properties[field]; !ok || !containsString(schema.Required, field) {
				t.Errorf("%q schema missing required field %q: %s", name, field, raw)
			}
		}
		if !strings.Contains(tool.Description, "1030") || !strings.Contains(tool.Description, "71") {
			t.Errorf("%q description omits supported networks: %q", name, tool.Description)
		}
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestGetERC20AllowanceOverStreamableHTTP(t *testing.T) {
	session, ctx, cleanup := approvalMCPClient(t)
	defer cleanup()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_erc20_allowance", Arguments: map[string]any{
		"chainId": 1030,
		"owner":   "0x1111111111111111111111111111111111111111",
		"token":   "0x2222222222222222222222222222222222222222",
		"spender": "0x3333333333333333333333333333333333333333",
	}})
	if err != nil || result.IsError || len(result.Content) != 1 {
		t.Fatalf("allowance query failed: %+v, %v", result, err)
	}
	block, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected text result, got %T", result.Content[0])
	}
	var decoded any
	if err := json.Unmarshal([]byte(block.Text), &decoded); err != nil {
		t.Fatal(err)
	}
	var structured any
	structuredJSON, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(structuredJSON, &structured); err != nil || !reflect.DeepEqual(decoded, structured) {
		t.Fatalf("text and structured content differ: %s / %s", block.Text, structuredJSON)
	}
	if !strings.Contains(block.Text, `"allowance":"42"`) || !strings.Contains(block.Text, `"chainId":1030`) {
		t.Fatalf("unexpected allowance output: %s", block.Text)
	}
}

func TestPrepareERC20ApprovalOverStreamableHTTP(t *testing.T) {
	session, ctx, cleanup := approvalMCPClient(t)
	defer cleanup()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "prepare_erc20_approval", Arguments: map[string]any{
		"chainId": 1030,
		"owner":   "0x1111111111111111111111111111111111111111",
		"token":   "0x2222222222222222222222222222222222222222",
		"spender": "0x3333333333333333333333333333333333333333",
		"amount":  "0",
	}})
	if err != nil || result.IsError || len(result.Content) != 1 {
		t.Fatalf("approval preparation failed: %+v, %v", result, err)
	}
	block, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected text result, got %T", result.Content[0])
	}
	var payload struct {
		TargetAllowance string `json:"targetAllowance"`
		WalletRequest   struct {
			Params []struct {
				Data string `json:"data"`
			} `json:"params"`
		} `json:"walletRequest"`
	}
	if err := json.Unmarshal([]byte(block.Text), &payload); err != nil || payload.TargetAllowance != "0" || len(payload.WalletRequest.Params) != 1 || !strings.HasPrefix(payload.WalletRequest.Params[0].Data, "0x095ea7b3") || !strings.HasSuffix(payload.WalletRequest.Params[0].Data, strings.Repeat("0", 64)) {
		t.Fatalf("unexpected zero approval output: %s", block.Text)
	}
	var decoded, structured any
	if err := json.Unmarshal([]byte(block.Text), &decoded); err != nil {
		t.Fatal(err)
	}
	structuredJSON, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(structuredJSON, &structured); err != nil || !reflect.DeepEqual(decoded, structured) {
		t.Fatalf("text and structured content differ: %s / %s", block.Text, structuredJSON)
	}
}

func TestPrepareERC20ApprovalRejectsInvalidAmount(t *testing.T) {
	session, ctx, cleanup := approvalMCPClient(t)
	defer cleanup()
	for _, amount := range []string{"", "all", "unlimited", "1.5", "-1"} {
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "prepare_erc20_approval", Arguments: map[string]any{
			"chainId": 1030,
			"owner":   "0x1111111111111111111111111111111111111111",
			"token":   "0x2222222222222222222222222222222222222222",
			"spender": "0x3333333333333333333333333333333333333333",
			"amount":  amount,
		}})
		if err != nil || !result.IsError || len(result.Content) != 1 || result.StructuredContent != nil {
			t.Fatalf("amount %q should fail as a tool error: %+v, %v", amount, result, err)
		}
		block, ok := result.Content[0].(*mcp.TextContent)
		if !ok || !strings.Contains(block.Text, "amount") || !strings.Contains(block.Text, "decimal") || strings.Contains(block.Text, "unlimited") {
			t.Fatalf("amount %q leaked internal error: %q", amount, block.Text)
		}
	}
}
