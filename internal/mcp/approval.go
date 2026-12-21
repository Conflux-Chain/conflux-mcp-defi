package mcp

import (
	"context"
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

const (
	getERC20AllowanceTool    = "get_erc20_allowance"
	prepareERC20ApprovalTool = "prepare_erc20_approval"
)

type erc20AllowanceInput struct {
	ChainID int    `json:"chainId" jsonschema:"Conflux eSpace mainnet (1030) or testnet (71)"`
	Owner   string `json:"owner" jsonschema:"20-byte EVM address with 0x prefix"`
	Token   string `json:"token" jsonschema:"ERC-20 contract address"`
	Spender string `json:"spender" jsonschema:"20-byte EVM address with 0x prefix"`
}

type erc20ApprovalInput struct {
	ChainID int    `json:"chainId" jsonschema:"Conflux eSpace mainnet (1030) or testnet (71)"`
	Owner   string `json:"owner" jsonschema:"20-byte EVM address with 0x prefix"`
	Token   string `json:"token" jsonschema:"ERC-20 contract address"`
	Spender string `json:"spender" jsonschema:"20-byte EVM address with 0x prefix"`
	Amount  string `json:"amount" jsonschema:"Decimal integer string in the token minimum unit"`
}

func registerApprovalTools(server *mcp.Server, approvalService *service.ApprovalService) {
	if approvalService == nil {
		return
	}
	registerERC20AllowanceTool(server, approvalService)
	registerERC20ApprovalTool(server, approvalService)
}

func registerERC20AllowanceTool(server *mcp.Server, approvalService *service.ApprovalService) {
	schema, err := jsonschema.For[erc20AllowanceInput](nil)
	if err != nil {
		panic(err)
	}
	schema.Properties["chainId"].Enum = []any{service.MainnetChainID, service.TestnetChainID}
	mcp.AddTool(server, &mcp.Tool{
		Name:        getERC20AllowanceTool,
		Description: "Get the current ERC-20 allowance for an owner and spender on Conflux eSpace. Pass chainId 1030 or 71, owner, token contract, and spender as 0x EVM addresses. The service only reads chain state.",
		InputSchema: schema,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, getERC20Allowance(approvalService))
}

func registerERC20ApprovalTool(server *mcp.Server, approvalService *service.ApprovalService) {
	schema, err := jsonschema.For[erc20ApprovalInput](nil)
	if err != nil {
		panic(err)
	}
	schema.Properties["chainId"].Enum = []any{service.MainnetChainID, service.TestnetChainID}
	mcp.AddTool(server, &mcp.Tool{
		Name:        prepareERC20ApprovalTool,
		Description: "Prepare a standard ERC-20 approve transaction for a plugin wallet. Pass chainId 1030 or 71, owner, token contract, spender, and amount as a non-negative decimal integer string in the token minimum unit. Pass amount 0 to revoke the allowance. The service never signs or broadcasts.",
		InputSchema: schema,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, prepareERC20Approval(approvalService))
}

func getERC20Allowance(approvalService *service.ApprovalService) func(context.Context, *mcp.CallToolRequest, erc20AllowanceInput) (*mcp.CallToolResult, service.ERC20Allowance, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in erc20AllowanceInput) (*mcp.CallToolResult, service.ERC20Allowance, error) {
		if approvalService == nil {
			return nil, service.ERC20Allowance{}, errors.New("approval service unavailable")
		}
		owner, token, spender, err := parseApprovalAddresses(in.Owner, in.Token, in.Spender)
		if err != nil {
			return nil, service.ERC20Allowance{}, err
		}
		output, err := approvalService.GetERC20Allowance(ctx, in.ChainID, owner, token, spender)
		return nil, output, err
	}
}

func prepareERC20Approval(approvalService *service.ApprovalService) func(context.Context, *mcp.CallToolRequest, erc20ApprovalInput) (*mcp.CallToolResult, service.ApprovalPreparation, error) {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in erc20ApprovalInput) (*mcp.CallToolResult, service.ApprovalPreparation, error) {
		if approvalService == nil {
			return nil, service.ApprovalPreparation{}, errors.New("approval service unavailable")
		}
		owner, token, spender, err := parseApprovalAddresses(in.Owner, in.Token, in.Spender)
		if err != nil {
			return nil, service.ApprovalPreparation{}, err
		}
		amount, err := parseAmount(in.Amount, false)
		if err != nil {
			return nil, service.ApprovalPreparation{}, err
		}
		output, err := approvalService.PrepareERC20Approval(ctx, in.ChainID, owner, token, spender, amount)
		return nil, output, err
	}
}

func parseApprovalAddresses(owner, token, spender string) (common.Address, common.Address, common.Address, error) {
	ownerAddress, err := parseEVMAddress(owner)
	if err != nil {
		return common.Address{}, common.Address{}, common.Address{}, errors.New("invalid owner, token or spender address")
	}
	tokenAddress, err := parseEVMAddress(token)
	if err != nil {
		return common.Address{}, common.Address{}, common.Address{}, errors.New("invalid owner, token or spender address")
	}
	spenderAddress, err := parseEVMAddress(spender)
	if err != nil {
		return common.Address{}, common.Address{}, common.Address{}, errors.New("invalid owner, token or spender address")
	}
	return ownerAddress, tokenAddress, spenderAddress, nil
}
