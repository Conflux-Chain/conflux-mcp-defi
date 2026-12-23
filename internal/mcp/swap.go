package mcp

import (
	"context"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

const (
	quoteSwapTool   = "quote_swap"
	prepareSwapTool = "prepare_swap"
)

type quoteSwapInput struct {
	DEX       string `json:"dex,omitempty" jsonschema:"swappi (default), wallfreex, or all for comparison"`
	ChainID   int    `json:"chainId" jsonschema:"Conflux eSpace mainnet (1030) or testnet (71)"`
	TokenIn   string `json:"tokenIn" jsonschema:"CFX or a nonzero ERC-20 contract address"`
	TokenOut  string `json:"tokenOut" jsonschema:"CFX or a nonzero ERC-20 contract address"`
	AmountIn  string `json:"amountIn,omitempty" jsonschema:"Exact input in tokenIn minimum units, as a positive uint256 decimal string"`
	AmountOut string `json:"amountOut,omitempty" jsonschema:"Exact output in tokenOut minimum units, as a positive uint256 decimal string"`
}

type prepareSwapInput struct {
	ChainID     int               `json:"chainId" jsonschema:"Conflux eSpace mainnet (1030) or testnet (71)"`
	From        string            `json:"from" jsonschema:"Nonzero 0x EVM address that pays and receives"`
	Quote       service.SwapQuote `json:"quote" jsonschema:"Return the user-confirmed quote object unchanged"`
	SlippageBps int               `json:"slippageBps" jsonschema:"Required user-approved slippage in basis points, 0 to 5000 inclusive (50 means 0.5%)"`
}

// Test presence before decoding into strings. An empty second amount must
// never turn into an omitted field, including inside a returned quote.
func requireSwapAmount(s *jsonschema.Schema) {
	s.OneOf = []*jsonschema.Schema{{Required: []string{"amountIn"}}, {Required: []string{"amountOut"}}}
	for _, key := range []string{"amountIn", "amountOut"} {
		s.Properties[key].Pattern = "^0*[1-9][0-9]{0,77}$"
	}
}

func schemaWithQuote[T any]() *jsonschema.Schema {
	s := chainSchema[T]()
	quote := s.Properties["quote"]
	if list := s.Properties["quotes"]; list != nil {
		min := 1
		list.MinItems = &min
		quote = list.Items.Properties["quote"]
	}
	quote.Properties["chainId"].Enum = s.Properties["chainId"].Enum
	requireSwapAmount(quote)
	quote.Properties["dex"].Enum = []any{"swappi", "wallfreex"}
	quote.Properties["quotedAmount"].Pattern = quote.Properties["amountIn"].Pattern
	return s
}

func registerSwapTools(server *mcp.Server, swaps *service.SwapService) {
	quote := chainSchema[quoteSwapInput]()
	requireSwapAmount(quote)
	quote.Properties["dex"].Enum = []any{"swappi", "wallfreex", "all"}
	mcp.AddTool(server, &mcp.Tool{
		Name:         quoteSwapTool,
		Description:  "Quote a swap without a wallet on Conflux eSpace (1030 or 71). Use dex swappi (default), wallfreex or all. Specify CFX or standard ERC-20 addresses and one fixed amount in minimum units. Compare quotedAmount as integers: higher for amountIn, lower for amountOut. Equal amounts tie. If failures is present, comparison is incomplete. Review routes, price impact and warnings. Pass the selected quotes[i].quote to prepare_swap. Quotes do not lock prices.",
		InputSchema:  quote,
		OutputSchema: schemaWithQuote[service.SwapQuotes](),
		Annotations:  &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in quoteSwapInput) (*mcp.CallToolResult, service.SwapQuotes, error) {
		request := service.SwapQuoteRequest{ChainID: in.ChainID, DEX: in.DEX, TokenIn: in.TokenIn, TokenOut: in.TokenOut}
		var err error
		if in.AmountIn != "" {
			request.AmountIn, err = parseAmount(strings.TrimLeft(in.AmountIn, "0"), false)
		} else {
			request.AmountOut, err = parseAmount(strings.TrimLeft(in.AmountOut, "0"), false)
		}
		if err != nil {
			return nil, service.SwapQuotes{}, err
		}
		ctx, cancel := context.WithTimeout(ctx, toolRPCTimeout)
		defer cancel()
		return serviceResult(swaps.QuoteSwap(ctx, request))
	})

	prepare := schemaWithQuote[prepareSwapInput]()
	minBps, maxBps := 0.0, 5000.0
	prepare.Properties["slippageBps"].Minimum = &minBps
	prepare.Properties["slippageBps"].Maximum = &maxBps
	mcp.AddTool(server, &mcp.Tool{
		Name:         prepareSwapTool,
		Description:  "Recheck the selected quote.dex (swappi or wallfreex, never all) on Conflux eSpace (chainId 1030 or 71) with user-confirmed slippageBps. For quote_updated, ask the user to confirm the new quote. For approval_required, confirm approvalArgs with the user, pass them to prepare_erc20_approval and retry after execution. Only ready returns a walletRequest. The service never signs or broadcasts.",
		InputSchema:  prepare,
		OutputSchema: schemaWithQuote[service.SwapPreparation](),
		Annotations:  &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in prepareSwapInput) (*mcp.CallToolResult, service.SwapPreparation, error) {
		from, err := parseEVMAddress(in.From)
		if err != nil {
			return nil, service.SwapPreparation{}, err
		}
		ctx, cancel := context.WithTimeout(ctx, toolRPCTimeout)
		defer cancel()
		return serviceResult(swaps.PrepareSwap(ctx, in.ChainID, from, in.Quote, in.SlippageBps))
	})
}
