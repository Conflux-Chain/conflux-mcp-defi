//go:build integration

package service_test

import (
	"context"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

const (
	mainnetRPCURL = "https://evm.confluxrpc.com"
	testnetRPCURL = "https://evmtestnet.confluxrpc.com"

	// The wrapped CFX contracts hold CFX on both networks, so they are suitable
	// read-only senders for eth_estimateGas without using a wallet account.
	mainnetApprovalOwner = "0x14b2d3bc65e74dae1030eafd8ac30c533c976a9b"
	testnetApprovalOwner = "0x2ed3dddae5b2f321af0806181fbfa6d049be47d8"
	mainnetApprovalToken = "0xfe97e85d13abd9c1c33384e796f10b73905637ce"
	testnetApprovalToken = "0x7d682e65efc5c13bf4e394b8f376c48e6bae0355"
	approvalSpender      = "0x0000000000000000000000000000000000000001"
)

type approvalIntegrationNetwork struct {
	name    string
	chainID int
	url     string
	owner   string
	token   string
	spender string
}

type recordingApprovalCaller struct {
	client *rpc.Client
	calls  []string
}

func (c *recordingApprovalCaller) Call(ctx context.Context, chainID int, method string, result any, args ...any) error {
	if chainID != service.MainnetChainID && chainID != service.TestnetChainID {
		return nil
	}
	switch method {
	case "eth_getCode", "eth_call", "eth_estimateGas", "eth_gasPrice", "eth_getBalance":
		c.calls = append(c.calls, method)
	default:
		return &unexpectedApprovalRPCMethodError{method: method}
	}
	return c.client.CallContext(ctx, result, method, args...)
}

type unexpectedApprovalRPCMethodError struct{ method string }

func (e *unexpectedApprovalRPCMethodError) Error() string {
	return "unexpected integration RPC method: " + e.method
}

func TestERC20ApprovalReadOnlyIntegration(t *testing.T) {
	for _, network := range approvalIntegrationNetworks() {
		network := network
		t.Run(network.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			client, err := rpc.DialContext(ctx, network.url)
			if err != nil {
				t.Skipf("RPC unavailable at %s: %v", network.url, err)
			}
			defer client.Close()

			caller := &recordingApprovalCaller{client: client}
			owner := common.HexToAddress(network.owner)
			token := common.HexToAddress(network.token)
			spender := common.HexToAddress(network.spender)
			approval := service.NewApprovalService(caller)

			allowance, err := approval.GetERC20Allowance(ctx, network.chainID, owner, token, spender)
			if err != nil {
				t.Fatalf("allowance read failed: %v", err)
			}
			if allowance.ChainID != network.chainID || allowance.Allowance == "" {
				t.Fatalf("invalid allowance result: %+v", allowance)
			}

			prepared, err := approval.PrepareERC20Approval(ctx, network.chainID, owner, token, spender, big.NewInt(0))
			if err != nil {
				t.Fatalf("zero-amount approval preparation failed: %v", err)
			}
			if prepared.TargetAllowance != "0" || prepared.WalletRequest.Method != "eth_sendTransaction" {
				t.Fatalf("invalid zero-amount preparation: %+v", prepared)
			}
			if !strings.HasPrefix(prepared.WalletRequest.Params[0].Data, "0x095ea7b3") {
				t.Fatalf("approval request does not use approve ABI: %+v", prepared.WalletRequest)
			}
			t.Logf("chainId=%d allowance=%s gas=%s gasPrice=%s reservedFee=%s rpcCalls=%s", network.chainID, allowance.Allowance, prepared.FeeEstimate.Gas, prepared.FeeEstimate.GasPrice, prepared.FeeEstimate.ReservedFee, strings.Join(caller.calls, ","))
		})
	}
}

func approvalIntegrationNetworks() []approvalIntegrationNetwork {
	return []approvalIntegrationNetwork{
		{
			name: "mainnet", chainID: service.MainnetChainID,
			url:     envOrDefault("DEFI_MCP_RPC_MAINNET_URL", mainnetRPCURL),
			owner:   envOrDefault("DEFI_MCP_APPROVAL_MAINNET_OWNER", mainnetApprovalOwner),
			token:   envOrDefault("DEFI_MCP_APPROVAL_MAINNET_TOKEN", mainnetApprovalToken),
			spender: envOrDefault("DEFI_MCP_APPROVAL_MAINNET_SPENDER", approvalSpender),
		},
		{
			name: "testnet", chainID: service.TestnetChainID,
			url:     envOrDefault("DEFI_MCP_RPC_TESTNET_URL", testnetRPCURL),
			owner:   envOrDefault("DEFI_MCP_APPROVAL_TESTNET_OWNER", testnetApprovalOwner),
			token:   envOrDefault("DEFI_MCP_APPROVAL_TESTNET_TOKEN", testnetApprovalToken),
			spender: envOrDefault("DEFI_MCP_APPROVAL_TESTNET_SPENDER", approvalSpender),
		},
	}
}

func envOrDefault(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
