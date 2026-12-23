package mcp

import (
	"context"
	"errors"
	"fmt"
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
	erc20WhitelistHint       = "If isWhitelisted is false, ask the user to verify the network and token contract address. Listing does not guarantee safety."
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

func registerTransferTools(server *mcp.Server, transferService *service.TransferService) {
	if transferService == nil {
		return
	}
	registerCFXTransferTool(server, transferService)
	registerERC20TransferTool(server, transferService)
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

func erc20PreparationSchema[T any]() *jsonschema.Schema {
	schema, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err)
	}
	schema.Properties["isWhitelisted"].Description = erc20WhitelistHint
	return schema
}

func registerERC20TransferTool(server *mcp.Server, transferService *service.TransferService) {
	schema, err := jsonschema.For[erc20TransferInput](nil)
	if err != nil {
		panic(err)
	}
	schema.Properties["chainId"].Enum = []any{service.MainnetChainID, service.TestnetChainID}
	mcp.AddTool(server, &mcp.Tool{
		Name:         prepareERC20TransferTool,
		Description:  "Simulate and prepare a standard ERC-20 transfer for a plugin wallet. Pass chainId 1030 or 71, from, to, token contract, and amount as a decimal integer string in the token minimum unit. The service never signs or broadcasts. " + erc20WhitelistHint,
		InputSchema:  schema,
		OutputSchema: erc20PreparationSchema[service.ERC20TransferPreparation](),
		Annotations:  &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, prepareERC20Transfer(transferService))
}

func prepareCFXTransfer(transferService *service.TransferService) func(context.Context, *mcp.CallToolRequest, cfxTransferInput) (*mcp.CallToolResult, service.TransferPreparation, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in cfxTransferInput) (*mcp.CallToolResult, service.TransferPreparation, error) {
		if transferService == nil {
			return preparationResult(service.TransferPreparation{}, errors.New("transfer service unavailable"))
		}
		ctx, cancel := context.WithTimeout(ctx, toolRPCTimeout)
		defer cancel()
		from, to, err := parseTransferAddresses(in.From, in.To)
		if err != nil {
			return nil, service.TransferPreparation{}, err
		}
		if in.Amount == "all" {
			return preparationResult(transferService.PrepareCFXTransferAll(ctx, in.ChainID, from, to))
		}
		amount, err := preparationAmount(in.Amount, prepareCFXTransferTool)
		if err != nil {
			return nil, service.TransferPreparation{}, err
		}
		return preparationResult(transferService.PrepareCFXTransfer(ctx, in.ChainID, from, to, amount))
	}
}

func prepareERC20Transfer(transferService *service.TransferService) func(context.Context, *mcp.CallToolRequest, erc20TransferInput) (*mcp.CallToolResult, service.ERC20TransferPreparation, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in erc20TransferInput) (*mcp.CallToolResult, service.ERC20TransferPreparation, error) {
		if transferService == nil {
			return preparationResult(service.ERC20TransferPreparation{}, errors.New("transfer service unavailable"))
		}
		ctx, cancel := context.WithTimeout(ctx, toolRPCTimeout)
		defer cancel()
		from, to, err := parseTransferAddresses(in.From, in.To)
		if err != nil {
			return nil, service.ERC20TransferPreparation{}, err
		}
		token, err := preparationAddress("token", in.Token)
		if err != nil {
			return nil, service.ERC20TransferPreparation{}, err
		}
		amount, err := preparationAmount(in.Amount, prepareERC20TransferTool)
		if err != nil {
			return nil, service.ERC20TransferPreparation{}, err
		}
		return preparationResult(transferService.PrepareERC20Transfer(ctx, in.ChainID, from, to, token, amount))
	}
}

func parseTransferAddresses(from, to string) (common.Address, common.Address, error) {
	fromAddress, err := preparationAddress("from", from)
	if err != nil {
		return common.Address{}, common.Address{}, err
	}
	toAddress, err := preparationAddress("to", to)
	if err != nil {
		return common.Address{}, common.Address{}, err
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

func preparationResult[T any](out T, err error) (*mcp.CallToolResult, T, error) {
	return serviceResult(out, service.PublicPreparationError(err))
}

func preparationAddress(field, value string) (common.Address, error) {
	address, err := parseEVMAddress(value)
	if err != nil || address == (common.Address{}) {
		return common.Address{}, serviceToolError{addressHint(field)}
	}
	return address, nil
}

func addressHint(field string) error {
	return fmt.Errorf("Pass %s as a nonzero 20-byte address with a 0x prefix.", field)
}

func amountHint(tool string) error {
	if tool == prepareCFXTransferTool {
		return errors.New("Pass amount as a non-negative decimal integer string in Drip (uint256) or use all.")
	}
	return errors.New("Pass amount as a non-negative decimal integer string in token minimum units (uint256).")
}

func preparationAmount(value, tool string) (*big.Int, error) {
	if len(strings.TrimLeft(value, "0")) > 78 {
		return nil, serviceToolError{amountHint(tool)}
	}
	amount, err := parseAmount(value, false)
	if err != nil || amount.BitLen() > 256 {
		return nil, serviceToolError{amountHint(tool)}
	}
	return amount, nil
}
