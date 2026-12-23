//go:build integration

package main

import (
	"context"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

// Only read chain state and inspect wallet previews. The public owner is also
// used in the existing approval integration test.
func TestTransferApprovalReadOnlyIntegration(t *testing.T) {
	bothNetworks(t, func(t *testing.T, r readOnlyRPC) {
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		token := swapUSDT
		if r.id == 71 {
			token = testUSDT
		}
		var height hexutil.Uint64
		if err := r.Call(ctx, r.id, "eth_blockNumber", &height); err != nil {
			t.Fatal(err)
		}
		for address, contract := range map[string]bool{publicOwner: false, token: true, transferTo: false, emptyFeeOwner: false} {
			var code hexutil.Bytes
			if err := r.Call(ctx, r.id, "eth_getCode", &code, address, "latest"); err != nil || (len(code) > 0) != contract {
				t.Fatalf("contract check for %s: expected contract=%t, err=%v", address, contract, err)
			}
		}
		session, _, cleanup := servicesMCPClient(t, newHandlerWithServices(nil, service.NewTransferService(r), service.NewApprovalService(r), nil, nil))
		defer cleanup()
		readToken := func(data string) *big.Int {
			var word common.Hash
			if err := r.Call(ctx, r.id, "eth_call", &word, map[string]string{"from": publicOwner, "to": token, "data": data}, "latest"); err != nil {
				t.Fatal(err)
			}
			return word.Big()
		}
		ownerWord := fmt.Sprintf("%064s", publicOwner[2:])
		spenderWord := fmt.Sprintf("%064s", transferTo[2:])
		args := map[string]any{"chainId": r.id, "from": publicOwner, "to": transferTo}
		checkLiveShortfall(t, ctx, session, "prepare_cfx_transfer", args, "10 Drip excluding", func() *big.Int {
			var balance hexutil.Big
			if err := r.Call(ctx, r.id, "eth_getBalance", &balance, publicOwner, "latest"); err != nil {
				t.Fatal(err)
			}
			return balance.ToInt()
		})
		args["token"] = token
		checkLiveShortfall(t, ctx, session, "prepare_erc20_transfer", args, common.HexToAddress(token).Hex()+", short by 10 minimum units", func() *big.Int {
			return readToken("0x70a08231" + ownerWord)
		})
		approval := map[string]any{"chainId": r.id, "owner": publicOwner, "token": publicOwner, "spender": transferTo}
		checkMCPError(t, ctx, session, "get_erc20_allowance", approval, "no token contract")
		approval["token"] = token
		expected := readToken("0xdd62ed3e" + ownerWord + spenderWord)
		got := liveTool[service.ERC20Allowance](t, session, "get_erc20_allowance", approval)
		if got.Allowance != expected.String() {
			t.Fatalf("allowance=%s, want %s", got.Allowance, expected)
		}
		approval["amount"] = "0"
		out := liveTool[service.ApprovalPreparation](t, session, "prepare_erc20_approval", approval)
		if out.CurrentAllowance != got.Allowance || out.TargetAllowance != "0" || len(out.WalletRequest.Params) != 1 ||
			out.WalletRequest.Params[0].Data != "0x095ea7b3"+spenderWord+strings.Repeat("0", 64) {
			t.Fatal("invalid zero approval preview")
		}
		checkLiveFeeShortfalls(t, ctx, session, r, token)
		t.Logf("chainId=%d startBlock=%d USDT=%s allowance=%s zero approval gas=%s reservedFee=%s Drip", r.id, height, token, got.Allowance, out.FeeEstimate.Gas, out.FeeEstimate.ReservedFee)
	})
}

func checkLiveShortfall(t *testing.T, ctx context.Context, session *mcp.ClientSession, name string, args map[string]any, want string, read func() *big.Int) {
	t.Helper()
	checkStableShortfall(t, ctx, session, name, args, read, func(balance *big.Int) string {
		args["amount"] = new(big.Int).Add(balance, big.NewInt(10)).String()
		return want
	})
}

// Balance, gas or price can change between independent reads and MCP's read.
// Retry only a changed observation, never a mismatch on a stable sample.
func checkStableShortfall(t *testing.T, ctx context.Context, session *mcp.ClientSession, name string, args map[string]any, read func() *big.Int, expect func(*big.Int) string) {
	t.Helper()
	for range 3 {
		before := read()
		want := expect(before)
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(err)
		}
		if before.Cmp(read()) != 0 {
			continue
		}
		if !result.IsError || result.StructuredContent != nil || len(result.Content) != 1 {
			t.Fatalf("%s expected only a tool error", name)
		}
		block, ok := result.Content[0].(*mcp.TextContent)
		if !ok || !strings.Contains(block.Text, want) || strings.Contains(block.Text, "walletRequest") {
			t.Fatalf("%s expected shortfall %q", name, want)
		}
		t.Logf("chainId=%v %s reference=%s amount=%s hint=%s", args["chainId"], name, before, args["amount"], block.Text)
		return
	}
	t.Fatal("no stable sample for", name)
}

// A public address without CFX exercises the full network fee shortfall.
// Zero is a valid ERC-20 transfer amount, even without a token balance.
const emptyFeeOwner = "0x0000000000000000000000000000000000000808"

func checkLiveFeeShortfalls(t *testing.T, ctx context.Context, session *mcp.ClientSession, r readOnlyRPC, token string) {
	t.Helper()
	var balance hexutil.Big
	if err := r.Call(ctx, r.id, "eth_getBalance", &balance, emptyFeeOwner, "latest"); err != nil || balance.ToInt().Sign() != 0 {
		t.Fatal("expected an unfunded address", err)
	}
	payload := fmt.Sprintf("%064s%064x", transferTo[2:], 0)
	for _, tc := range []struct{ name, amount, selector string }{
		{"prepare_cfx_transfer", "all", ""},
		{"prepare_erc20_transfer", "0", "0xa9059cbb"},
		{"prepare_erc20_approval", "0", "0x095ea7b3"},
	} {
		args := map[string]any{"chainId": r.id, "from": emptyFeeOwner, "to": transferTo, "amount": tc.amount}
		tx := map[string]string{"from": emptyFeeOwner, "to": transferTo, "value": "0x0"}
		if tc.selector != "" {
			args["token"] = token
			tx = map[string]string{"from": emptyFeeOwner, "to": token, "data": tc.selector + payload}
		}
		if tc.name == "prepare_erc20_approval" {
			args = map[string]any{"chainId": r.id, "owner": emptyFeeOwner, "token": token, "spender": transferTo, "amount": "0"}
		}
		readFee := func() *big.Int {
			var gas, price hexutil.Big
			if err := r.Call(ctx, r.id, "eth_estimateGas", &gas, tx); err != nil {
				t.Fatal(err)
			}
			if err := r.Call(ctx, r.id, "eth_gasPrice", &price); err != nil {
				t.Fatal(err)
			}
			cost := new(big.Int).Mul(gas.ToInt(), price.ToInt())
			margin := new(big.Int).Div(new(big.Int).Add(cost, big.NewInt(4)), big.NewInt(5))
			return new(big.Int).Add(cost, margin)
		}
		checkStableShortfall(t, ctx, session, tc.name, args, readFee, func(fee *big.Int) string {
			return "short by " + fee.String() + " Drip"
		})
	}
}
