package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/scan"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/postest"
)

func schemaFromTool(t *testing.T, raw any) *jsonschema.Schema {
	t.Helper()
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(data, &schema); err != nil || schema.Type != "object" {
		t.Fatalf("expected object schema: %s, %v", data, err)
	}
	return &schema
}

func TestWhitelistOverStreamableHTTP(t *testing.T) {
	server := httptest.NewServer(newHandler())
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	list, err := session.ListTools(ctx, nil)
	if err != nil || len(list.Tools) != 2 {
		t.Fatalf("expected two tools: %v, %v", list, err)
	}
	var tool *mcp.Tool
	var overview *mcp.Tool
	for _, candidate := range list.Tools {
		switch candidate.Name {
		case "list_whitelisted_tokens":
			tool = candidate
		case "get_asset_overview":
			overview = candidate
		}
	}
	if tool == nil || overview == nil {
		t.Fatalf("missing asset tools: %+v", list.Tools)
	}
	if tool.Name != "list_whitelisted_tokens" || !strings.Contains(tool.Description, "chainId") {
		t.Fatalf("unexpected tool: %+v", tool)
	}
	input := schemaFromTool(t, tool.InputSchema)
	id := input.Properties["chainId"]
	if len(input.Properties) != 1 || !slices.Equal(input.Required, []string{"chainId"}) ||
		id == nil || id.Type != "integer" || len(id.Enum) != 2 {
		t.Fatalf("bad input schema: %v", tool.InputSchema)
	}
	out := schemaFromTool(t, tool.OutputSchema)
	tokens := out.Properties["tokens"]
	if tokens == nil || tokens.Items == nil || !slices.Contains(out.Required, "chainId") || !slices.Contains(out.Required, "tokens") {
		t.Fatalf("bad output schema: %v", tool.OutputSchema)
	}
	for _, name := range []string{"address", "name", "symbol", "decimals"} {
		if !slices.Contains(tokens.Items.Required, name) {
			t.Errorf("missing required token field %q", name)
		}
	}
	output, err := out.Resolve(nil)
	if err != nil {
		t.Fatal(err)
	}

	call := func(t *testing.T, args any) (*mcp.CallToolResult, string) {
		t.Helper()
		res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool.Name, Arguments: args})
		if err != nil || len(res.Content) != 1 {
			t.Fatalf("expected one content block: %v, %v", res, err)
		}
		block, ok := res.Content[0].(*mcp.TextContent)
		if !ok {
			t.Fatalf("expected text, got %T", res.Content[0])
		}
		return res, block.Text
	}

	for _, chainID := range []int{1030, 71} {
		res, text := call(t, map[string]int{"chainId": chainID})
		if res.IsError {
			t.Fatal(text)
		}
		var decoded any
		decoder := json.NewDecoder(strings.NewReader(text))
		decoder.UseNumber()
		if !json.Valid([]byte(text)) || decoder.Decode(&decoded) != nil || !reflect.DeepEqual(decoded, res.StructuredContent) {
			t.Fatal("text and structuredContent differ")
		}
		// The SDK preserves numbers as json.Number. The validator expects
		// the native JSON representation produced by json.Unmarshal.
		var instance any
		if err := json.Unmarshal([]byte(text), &instance); err != nil {
			t.Fatal(err)
		}
		if err := output.Validate(instance); err != nil {
			t.Fatal(err)
		}
		var got struct {
			ChainID int             `json:"chainId"`
			Tokens  []service.Token `json:"tokens"`
		}
		if err := json.Unmarshal([]byte(text), &got); err != nil {
			t.Fatal(err)
		}
		want, err := service.ListWhitelistedTokens(chainID)
		if err != nil || got.ChainID != chainID || !slices.Equal(got.Tokens, want) {
			t.Fatalf("wrong network or token data for %d", chainID)
		}
		rawTokens := instance.(map[string]any)["tokens"].([]any)
		for i, token := range want {
			_, present := rawTokens[i].(map[string]any)["description"]
			if present != (token.Description != "") {
				t.Errorf("unexpected description presence for %s", token.Address)
			}
		}
		if chainID == 71 {
			for addr, source := range map[string]string{
				"0x349298b0e20df67defd6efb8f3170cf4a32722ef": "Fluent",
				"0xfbef97434ffd0587e5a1c88efd5f7bdc405ba6fa": "Venus",
			} {
				if !slices.ContainsFunc(got.Tokens, func(tok service.Token) bool {
					return tok.Symbol == "USDC" && tok.Address == addr && strings.Contains(tok.Description, source)
				}) {
					t.Errorf("missing USDC description for %s", addr)
				}
			}
		}
	}
	if res, _ := call(t, map[string]any{"chainId": 1030, "symbol": "USDT"}); !res.IsError || res.StructuredContent != nil {
		t.Error("unexpected parameter accepted")
	}

	for _, args := range []string{
		`{}`, `{"chainId":null}`, `{"chainId":"1030"}`, `{"chainId":"0x406"}`,
		`{"chainId":"mainnet"}`, `{"chainId":1}`, `{"chainId":true}`, `{"chainId":71.5}`,
	} {
		t.Run(args, func(t *testing.T) {
			res, text := call(t, json.RawMessage(args))
			if !res.IsError || !strings.Contains(text, "chainId") || res.StructuredContent != nil || strings.Contains(text, "tokens") {
				t.Fatalf("expected chainId tool error without token data: %+v %q", res, text)
			}
			if strings.Contains(text, "reflect.") || !strings.Contains(text, "1030") || !strings.Contains(text, "71") {
				t.Errorf("expected actionable network choices, got %q", text)
			}
		})
	}
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "unknown_tool"}); err == nil {
		t.Error("unknown tool must remain a protocol error")
	}

	overviewInput := schemaFromTool(t, overview.InputSchema)
	if len(overviewInput.Properties) != 2 || !slices.Equal(overviewInput.Required, []string{"chainId", "address"}) {
		t.Fatalf("bad asset overview input schema: %v", overview.InputSchema)
	}
	overviewOutput := schemaFromTool(t, overview.OutputSchema)
	for _, field := range []string{"chainId", "address", "quoteCurrency", "assets", "protocolAssets", "walletTotalQuote", "totalQuote", "valuationStatus"} {
		if !slices.Contains(overviewOutput.Required, field) {
			t.Errorf("missing overview output field %q", field)
		}
	}
	if overviewOutput.Properties["assets"] == nil || overviewOutput.Properties["assets"].Items == nil || !slices.Contains(overviewOutput.Properties["assets"].Items.Required, "quoteCurrency") {
		t.Errorf("asset items must require quoteCurrency: %v", overview.OutputSchema)
	}
}

type testAssetSource struct{}

func (testAssetSource) ListAccountTokens(context.Context, int, string) ([]scan.AccountToken, error) {
	return []scan.AccountToken{{Type: "native", Amount: "1000000000000000000", Name: "Conflux Network Token", Symbol: "CFX", Decimals: 18}}, nil
}

func (testAssetSource) GetTokenInfos(context.Context, int, []string) ([]scan.TokenInfo, error) {
	return nil, nil
}

func TestAssetPoSMCP(t *testing.T) {
	for _, fault := range []string{"", "timeout", "revert", "empty", "contradiction"} {
		r := &postest.RPC{Fault: fault}
		pools := service.NewPoSService(r, nil)
		session, ctx, cleanup := servicesMCPClient(t, newHandlerWithPoS(service.NewAssetService(testAssetSource{}, pools), nil, nil, nil, nil, pools))
		defer cleanup()
		args := map[string]any{"chainId": 71, "address": swapOwner}
		if fault != "" {
			checkMCPError(t, ctx, session, "get_asset_overview", args, "PoS")
			continue
		}
		got := callMCPTool(t, ctx, session, "get_asset_overview", args)
		if got["balanceSource"] != "mixed" || got["walletTotalQuote"] != "0" || len(got["protocolAssets"].([]any)) != 2 || got["valuationStatus"] != "incomplete" {
			t.Fatal(got)
		}
	}
}

func TestAssetOverviewOverStreamableHTTP(t *testing.T) {
	server := httptest.NewServer(newHandler(service.NewAssetService(testAssetSource{}, service.NewPoSService(&postest.RPC{}, nil))))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: server.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "get_asset_overview", Arguments: map[string]any{
		"chainId": 1030, "address": "0x672158893ce87d812befd2209bc1b7818fe48b2a",
	}})
	if err != nil || res.IsError || len(res.Content) != 1 {
		t.Fatalf("asset overview failed: %+v, %v", res, err)
	}
	block, ok := res.Content[0].(*mcp.TextContent)
	if !ok || !strings.Contains(block.Text, `"rawBalance":"500000000000000000000"`) || !strings.Contains(block.Text, `"protocol":"pos_pool"`) || !strings.Contains(block.Text, `"quoteCurrency":"USDT"`) || !strings.Contains(block.Text, `"kind":"native"`) {
		t.Fatalf("unexpected asset overview text: %q", block.Text)
	}
}
