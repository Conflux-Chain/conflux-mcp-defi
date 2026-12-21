//go:build integration

package service_test

import (
	"context"
	"math/big"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

const (
	mainnetRPCURL = "https://evm.confluxrpc.com"
	testnetRPCURL = "https://evmtestnet.confluxrpc.com"

	// This public EOA has no contract code and enough CFX for read-only
	// estimation on both networks. It is never used to sign or broadcast.
	approvalOwner        = "0x69a44e15f5718853e757866d000a98141d49da0d"
	mainnetApprovalToken = "0xfe97e85d13abd9c1c33384e796f10b73905637ce"
	testnetApprovalToken = "0x7d682e65efc5c13bf4e394b8f376c48e6bae0355"
	approvalSpender      = "0x0000000000000000000000000000000000000001"
)

type approvalIntegrationNetwork struct {
	name        string
	chainID     int
	url         string
	urlExplicit bool
	owner       string
	token       string
	spender     string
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
				if network.urlExplicit {
					t.Fatalf("configured RPC unavailable at %s: %v", network.url, err)
				}
				t.Skipf("default RPC unavailable at %s: %v", network.url, err)
			}
			defer client.Close()
			var actualChainID hexutil.Uint64
			if err := client.CallContext(ctx, &actualChainID, "eth_chainId"); err != nil {
				if network.urlExplicit {
					t.Fatalf("configured RPC chainId preflight failed: %v", err)
				}
				t.Skipf("default RPC chainId preflight unavailable at %s: %v", network.url, err)
			}
			if int(actualChainID) != network.chainID {
				t.Fatalf("RPC endpoint returned chainId %d, want %d", actualChainID, network.chainID)
			}

			caller := &recordingApprovalCaller{client: client}
			owner := parseIntegrationAddress(t, "owner", network.owner)
			token := parseIntegrationAddress(t, "token", network.token)
			spender := parseIntegrationAddress(t, "spender", network.spender)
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
			assertZeroApproveCalldata(t, prepared.WalletRequest.Params[0].Data, spender)
			t.Logf("chainId=%d allowance=%s gas=%s gasPrice=%s reservedFee=%s rpcCalls=%s", network.chainID, allowance.Allowance, prepared.FeeEstimate.Gas, prepared.FeeEstimate.GasPrice, prepared.FeeEstimate.ReservedFee, strings.Join(caller.calls, ","))
		})
	}
}

func approvalIntegrationNetworks() []approvalIntegrationNetwork {
	mainnetURL, mainnetURLExplicit := envOrDefaultWithPresence("DEFI_MCP_RPC_MAINNET_URL", mainnetRPCURL)
	testnetURL, testnetURLExplicit := envOrDefaultWithPresence("DEFI_MCP_RPC_TESTNET_URL", testnetRPCURL)
	return []approvalIntegrationNetwork{
		{
			name: "mainnet", chainID: service.MainnetChainID,
			url: mainnetURL, urlExplicit: mainnetURLExplicit,
			owner:   envOrDefault("DEFI_MCP_APPROVAL_MAINNET_OWNER", approvalOwner),
			token:   envOrDefault("DEFI_MCP_APPROVAL_MAINNET_TOKEN", mainnetApprovalToken),
			spender: envOrDefault("DEFI_MCP_APPROVAL_MAINNET_SPENDER", approvalSpender),
		},
		{
			name: "testnet", chainID: service.TestnetChainID,
			url: testnetURL, urlExplicit: testnetURLExplicit,
			owner:   envOrDefault("DEFI_MCP_APPROVAL_TESTNET_OWNER", approvalOwner),
			token:   envOrDefault("DEFI_MCP_APPROVAL_TESTNET_TOKEN", testnetApprovalToken),
			spender: envOrDefault("DEFI_MCP_APPROVAL_TESTNET_SPENDER", approvalSpender),
		},
	}
}

const approvalABI = `[{"type":"function","name":"approve","inputs":[{"name":"spender","type":"address"},{"name":"amount","type":"uint256"}],"outputs":[{"name":"","type":"bool"}]}]`

func parseIntegrationAddress(t *testing.T, field, value string) common.Address {
	t.Helper()
	if !strings.HasPrefix(value, "0x") || len(value) != 42 || !common.IsHexAddress(value) {
		t.Fatalf("invalid %s override %q: require 0x-prefixed 20-byte EVM address", field, value)
	}
	return common.HexToAddress(value)
}

func assertZeroApproveCalldata(t *testing.T, data string, spender common.Address) {
	t.Helper()
	contract, err := abi.JSON(strings.NewReader(approvalABI))
	if err != nil {
		t.Fatalf("parse approve ABI: %v", err)
	}
	raw, err := hexutil.Decode(data)
	if err != nil || len(raw) < 4 || string(raw[:4]) != string(contract.Methods["approve"].ID) {
		t.Fatalf("approval request does not use approve ABI: %s", data)
	}
	values, err := contract.Methods["approve"].Inputs.Unpack(raw[4:])
	if err != nil || len(values) != 2 {
		t.Fatalf("cannot decode approve calldata: %v", err)
	}
	decodedSpender, ok := values[0].(common.Address)
	decodedAmount, amountOK := values[1].(*big.Int)
	if !ok || !amountOK || decodedSpender != spender || decodedAmount.Sign() != 0 {
		t.Fatalf("approve calldata has spender=%v amount=%v, want spender=%v amount=0", decodedSpender, decodedAmount, spender)
	}
}

func envOrDefault(key, fallback string) string {
	value, _ := envOrDefaultWithPresence(key, fallback)
	return value
}

func envOrDefaultWithPresence(key, fallback string) (string, bool) {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value, true
	}
	return fallback, false
}
