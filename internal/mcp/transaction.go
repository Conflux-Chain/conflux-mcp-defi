package mcp

import (
	"context"

	"github.com/ethereum/go-ethereum/common"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

const transactionStatusTool = "get_transaction_status"

type transactionStatusInput struct {
	ChainID int    `json:"chainId" jsonschema:"Conflux eSpace mainnet (1030) or testnet (71)"`
	TxHash  string `json:"txHash" jsonschema:"32-byte transaction hash with 0x prefix"`
}

type transactionStatusReader interface {
	GetTransactionStatus(context.Context, int, common.Hash) (service.TransactionStatus, error)
}

func registerTransactionStatusTool(server *mcp.Server, transactions transactionStatusReader) {
	schema := chainSchema[transactionStatusInput]()
	schema.Properties["txHash"].Pattern = "^0x[0-9a-fA-F]{64}$"
	mcp.AddTool(server, &mcp.Tool{
		Name:        transactionStatusTool,
		Description: "Get one transaction on Conflux eSpace (chainId 1030 or 71) by txHash. Returns not_found, pending, executed or failed with confirmations, safe and finalized status. Mined transactions report the actual network fee in Drip separately from the sender's net CFX and ERC-20 changes in minimum units. Null amounts and erc20ChangesUnknownReason indicate incomplete evidence.",
		InputSchema: schema,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in transactionStatusInput) (*mcp.CallToolResult, service.TransactionStatus, error) {
		ctx, cancel := context.WithTimeout(ctx, toolRPCTimeout)
		defer cancel()
		return serviceResult(transactions.GetTransactionStatus(ctx, in.ChainID, common.HexToHash(in.TxHash)))
	})
}
