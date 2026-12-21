package mcp

import (
	"context"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

const (
	prepareCFXTransferTool   = "prepare_cfx_transfer"
	prepareERC20TransferTool = "prepare_erc20_transfer"
	transactionStatusTool    = "get_transaction_status"
)

type cfxTransferInput struct {
	ChainID int    `json:"chainId" jsonschema:"Conflux eSpace mainnet (1030) or testnet (71)"`
	From    string `json:"from" jsonschema:"20-byte EVM address with 0x prefix"`
	To      string `json:"to" jsonschema:"20-byte EVM address with 0x prefix"`
	Amount  string `json:"amount" jsonschema:"Decimal integer string in the minimum unit, or all"`
}

type erc20TransferInput struct {
	ChainID int    `json:"chainId" jsonschema:"Conflux eSpace mainnet (1030) or testnet (71)"`
	From    string `json:"from" jsonschema:"20-byte EVM address with 0x prefix"`
	To      string `json:"to" jsonschema:"20-byte EVM address with 0x prefix"`
	Token   string `json:"token" jsonschema:"ERC-20 contract address"`
	Amount  string `json:"amount" jsonschema:"Decimal integer string in the minimum unit"`
}

type transactionStatusInput struct {
	ChainID int    `json:"chainId" jsonschema:"Conflux eSpace mainnet (1030) or testnet (71)"`
	TxHash  string `json:"txHash" jsonschema:"32-byte transaction hash with 0x prefix"`
}

func registerTransferTools(server *mcp.Server, transferService *service.TransferService) {
	if transferService == nil {
		return
	}
	registerCFXTransferTool(server, transferService)
	registerERC20TransferTool(server, transferService)
	registerTransactionStatusTool(server, transferService)
	server.AddReceivingMiddleware(transferErrors)
}

func registerCFXTransferTool(server *mcp.Server, transferService *service.TransferService) {
	schema, err := jsonschema.For[cfxTransferInput](nil)
	if err != nil {
		panic(err)
	}
	schema.Properties["chainId"].Enum = []any{service.MainnetChainID, service.TestnetChainID}
	mcp.AddTool(server, &mcp.Tool{
		Name:        prepareCFXTransferTool,
		Description: "Prepare a CFX transfer for a plugin wallet. Pass chainId 1030 or 71, from, to, and amount as a decimal integer string in the minimum unit. Use amount all to transfer all available CFX after the estimated network fee. The service never signs or broadcasts.",
		InputSchema: schema,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, prepareCFXTransfer(transferService))
}

func registerERC20TransferTool(server *mcp.Server, transferService *service.TransferService) {
	schema, err := jsonschema.For[erc20TransferInput](nil)
	if err != nil {
		panic(err)
	}
	schema.Properties["chainId"].Enum = []any{service.MainnetChainID, service.TestnetChainID}
	mcp.AddTool(server, &mcp.Tool{
		Name:        prepareERC20TransferTool,
		Description: "Prepare a standard ERC-20 transfer for a plugin wallet. Pass chainId 1030 or 71, from, to, token contract, and amount as a decimal integer string in the token minimum unit. The service never signs or broadcasts.",
		InputSchema: schema,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, prepareERC20Transfer(transferService))
}

func registerTransactionStatusTool(server *mcp.Server, transferService *service.TransferService) {
	schema, err := jsonschema.For[transactionStatusInput](nil)
	if err != nil {
		panic(err)
	}
	schema.Properties["chainId"].Enum = []any{service.MainnetChainID, service.TestnetChainID}
	mcp.AddTool(server, &mcp.Tool{
		Name:        transactionStatusTool,
		Description: "Get the status of one transaction on Conflux eSpace. Pass chainId 1030 or 71 and a transaction hash. The result distinguishes not_found, pending, executed and failed and includes confirmations, safe and finalized information when available.",
		InputSchema: schema,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, getTransactionStatus(transferService))
}

func prepareCFXTransfer(transferService *service.TransferService) func(context.Context, *mcp.CallToolRequest, cfxTransferInput) (*mcp.CallToolResult, service.TransferPreparation, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in cfxTransferInput) (*mcp.CallToolResult, service.TransferPreparation, error) {
		if transferService == nil {
			return nil, service.TransferPreparation{}, errors.New("transfer service unavailable")
		}
		from, to, err := parseTransferAddresses(in.From, in.To)
		if err != nil {
			return nil, service.TransferPreparation{}, err
		}
		if in.Amount == "all" {
			output, err := transferService.PrepareCFXTransferAll(ctx, in.ChainID, from, to)
			return nil, output, err
		}
		amount, err := parseAmount(in.Amount, false)
		if err != nil {
			return nil, service.TransferPreparation{}, err
		}
		output, err := transferService.PrepareCFXTransfer(ctx, in.ChainID, from, to, amount)
		return nil, output, err
	}
}

func prepareERC20Transfer(transferService *service.TransferService) func(context.Context, *mcp.CallToolRequest, erc20TransferInput) (*mcp.CallToolResult, service.TransferPreparation, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in erc20TransferInput) (*mcp.CallToolResult, service.TransferPreparation, error) {
		if transferService == nil {
			return nil, service.TransferPreparation{}, errors.New("transfer service unavailable")
		}
		from, to, err := parseTransferAddresses(in.From, in.To)
		if err != nil {
			return nil, service.TransferPreparation{}, err
		}
		token, err := parseEVMAddress(in.Token)
		if err != nil {
			return nil, service.TransferPreparation{}, errors.New("invalid token address")
		}
		amount, err := parseAmount(in.Amount, false)
		if err != nil {
			return nil, service.TransferPreparation{}, err
		}
		output, err := transferService.PrepareERC20Transfer(ctx, in.ChainID, from, to, token, amount)
		return nil, output, err
	}
}

func getTransactionStatus(transferService *service.TransferService) func(context.Context, *mcp.CallToolRequest, transactionStatusInput) (*mcp.CallToolResult, service.TransactionStatus, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in transactionStatusInput) (*mcp.CallToolResult, service.TransactionStatus, error) {
		if transferService == nil {
			return nil, service.TransactionStatus{}, errors.New("transfer service unavailable")
		}
		hash, err := parseTransactionHash(in.TxHash)
		if err != nil {
			return nil, service.TransactionStatus{}, err
		}
		output, err := transferService.GetTransactionStatus(ctx, in.ChainID, hash)
		return nil, output, err
	}
}

func parseTransferAddresses(from, to string) (common.Address, common.Address, error) {
	fromAddress, err := parseEVMAddress(from)
	if err != nil {
		return common.Address{}, common.Address{}, errors.New("invalid sender or recipient address")
	}
	toAddress, err := parseEVMAddress(to)
	if err != nil {
		return common.Address{}, common.Address{}, errors.New("invalid sender or recipient address")
	}
	return fromAddress, toAddress, nil
}

func parseEVMAddress(value string) (common.Address, error) {
	if !strings.HasPrefix(value, "0x") || len(value) != 42 || !common.IsHexAddress(value) {
		return common.Address{}, errors.New("invalid EVM address")
	}
	return common.HexToAddress(value), nil
}

func parseAmount(value string, allowAll bool) (*big.Int, error) {
	if allowAll && value == "all" {
		return nil, nil
	}
	if value == "" || value == "all" {
		return nil, errors.New("amount must be a decimal integer string")
	}
	for _, character := range value {
		if character < '0' || character > '9' {
			return nil, errors.New("amount must be a decimal integer string")
		}
	}
	amount, ok := new(big.Int).SetString(value, 10)
	if !ok {
		return nil, errors.New("amount must be a decimal integer string")
	}
	return amount, nil
}

func parseTransactionHash(value string) (common.Hash, error) {
	if !strings.HasPrefix(value, "0x") || len(value) != 66 {
		return common.Hash{}, errors.New("invalid transaction hash")
	}
	if _, err := hex.DecodeString(value[2:]); err != nil {
		return common.Hash{}, errors.New("invalid transaction hash")
	}
	return common.HexToHash(value), nil
}

func transferErrors(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, req)
		call, ok := req.(*mcp.CallToolRequest)
		if err != nil || !ok {
			return result, err
		}
		if call.Params.Name != prepareCFXTransferTool && call.Params.Name != prepareERC20TransferTool && call.Params.Name != transactionStatusTool {
			return result, err
		}
		if response, ok := result.(*mcp.CallToolResult); ok && response.IsError {
			response.Content = []mcp.Content{&mcp.TextContent{Text: "Check chainId, addresses, amount and network availability. The service never signs or broadcasts transactions."}}
		}
		return result, nil
	}
}
