//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

const (
	publicOwner = "0x69a44e15f5718853e757866d000a98141d49da0d"
	mainUSDT0   = "0xaf37e8b6c9ed7f6318979f56fc287d76c30847ff"
	testUSDT    = "0x7d682e65efc5c13bf4e394b8f376c48e6bae0355"
	testETH     = "0xcd71270f82f319e0498ff98af8269c3f0d547c65"
)

type readOnlyRPC struct {
	id     int
	client *rpc.Client
}

func (r readOnlyRPC) Call(ctx context.Context, id int, method string, result any, args ...any) error {
	if id != r.id {
		return fmt.Errorf("unexpected chainId %d", id)
	}
	switch method {
	case "eth_chainId", "eth_getCode", "eth_call", "eth_getBlockByNumber", "eth_getBalance", "eth_estimateGas", "eth_gasPrice",
		"eth_getTransactionReceipt", "eth_getTransactionByHash", "eth_blockNumber", "trace_transaction":
		return r.client.CallContext(ctx, result, method, args...)
	default:
		return fmt.Errorf("unexpected RPC method %s", method)
	}
}

func bothNetworks(t *testing.T, run func(*testing.T, readOnlyRPC)) {
	t.Helper()
	for _, n := range []struct {
		name, env, defaultURL string
		id                    int
	}{
		{"mainnet", "DEFI_MCP_RPC_MAINNET_URL", "https://evm.confluxrpc.com", 1030},
		{"testnet", "DEFI_MCP_RPC_TESTNET_URL", "https://evmtestnet.confluxrpc.com", 71},
	} {
		t.Run(n.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			url := strings.TrimSpace(os.Getenv(n.env))
			configured := url != ""
			if !configured {
				url = n.defaultURL
			}
			client, err := rpc.DialContext(ctx, url)
			var actual hexutil.Uint64
			r := readOnlyRPC{n.id, client}
			if err == nil {
				defer client.Close()
				err = r.Call(ctx, n.id, "eth_chainId", &actual)
			}
			if err != nil {
				if configured {
					t.Fatalf("%s eth_chainId preflight failed (%T)", n.env, err)
				}
				t.Skipf("default %s eth_chainId unavailable (%T)", n.defaultURL, err)
			}
			if uint64(actual) != uint64(n.id) {
				t.Fatalf("eth_chainId=%d, want %d", actual, n.id)
			}
			t.Logf("verified eth_chainId=%d", actual)
			run(t, r)
		})
	}
}

// Bound each HTTP tool request separately so a live suite can exceed 30 seconds.
func liveTool[T any](t *testing.T, session *mcp.ClientSession, name string, args any) T {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	raw, err := json.Marshal(callMCPTool(t, ctx, session, name, args))
	if err != nil {
		t.Fatal(err)
	}
	var result T
	if err := json.Unmarshal(raw, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestSwapReadOnlyIntegration(t *testing.T) {
	bothNetworks(t, func(t *testing.T, r readOnlyRPC) {
		client := swappi.NewClient(r)
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		if err := client.Refresh(ctx, r.id); err != nil {
			t.Fatal(err)
		}
		session, _, closeSession := servicesMCPClient(t, newHandlerWithServices(nil, nil, nil, service.NewSwapService(client, r), nil))
		defer closeSession()
		usdt, other := swapUSDT, mainUSDT0
		approvalToken, approvalAmount := mainUSDT0, "10000"
		if r.id == 71 {
			usdt, other = testUSDT, testETH
			approvalToken, approvalAmount = usdt, "1000000000000000000"
		}

		pairs := []struct{ name, in, out, fixed, exactIn, exactOut string }{
			{"CFX_to_token", "CFX", other, "1000000000000000000", "swapExactETHForTokens", "swapETHForExactTokens"},
			{"token_to_CFX", usdt, "CFX", "10000000000000000", "swapExactTokensForETH", "swapTokensForExactETH"},
			{"token_to_token", usdt, other, "10000000000000000", "swapExactTokensForTokens", "swapTokensForExactTokens"},
		}
		var direct, routed int
		for _, pair := range pairs {
			t.Run(pair.name, func(t *testing.T) {
				// Use the live output of the first quote as the next fixed amount.
				field, amount := "amountIn", pair.fixed
				for _, method := range []string{pair.exactIn, pair.exactOut} {
					p := r.prepare(t, session, pair.in, pair.out, field, amount)
					field, amount = "amountOut", p.Quote.QuotedAmount
					if len(p.Quote.Path) == 2 {
						direct++
					} else {
						routed++
					}
					checkSwapPreview(t, p, method)
				}
			})
		}
		if direct+routed == len(pairs)*2 && (direct == 0 || routed == 0) {
			t.Errorf("live routes no longer cover both shapes: direct=%d routed=%d", direct, routed)
		}
		t.Run("approval_required", func(t *testing.T) {
			p := r.prepare(t, session, approvalToken, "CFX", "amountIn", approvalAmount)
			d, _ := swappi.DeploymentFor(r.id)
			want := service.SwapApprovalArgs{ChainID: r.id, Owner: common.HexToAddress(publicOwner).Hex(),
				Token: common.HexToAddress(approvalToken).Hex(), Spender: d.Router.Hex(), Amount: approvalAmount}
			if p.Status != "approval_required" || p.WalletRequest != nil || p.ApprovalArgs == nil || *p.ApprovalArgs != want ||
				p.RequiredAllowance != approvalAmount || units(t, p.CurrentAllowance).Cmp(units(t, approvalAmount)) >= 0 {
				t.Fatalf("unexpected approval result for public account: %+v", p)
			}
			t.Logf("block=%s allowance=%s approvalArgs=%+v", p.Quote.BlockNumber, p.CurrentAllowance, *p.ApprovalArgs)
		})
	})
}

func (r readOnlyRPC) prepare(t *testing.T, session *mcp.ClientSession, in, out, field, amount string) service.SwapPreparation {
	t.Helper()
	q := liveTool[service.SwapQuoteResult](t, session, "quote_swap", map[string]any{
		"chainId": r.id, "tokenIn": in, "tokenOut": out, field: amount,
	})
	if q.ChainID != r.id || q.Quote.ChainID != r.id || q.Quote.DEX != "swappi" || q.Quote.TokenIn != in || q.Quote.TokenOut != out ||
		(field == "amountIn" && q.Quote.AmountIn != amount) || (field == "amountOut" && q.Quote.AmountOut != amount) {
		t.Fatalf("unexpected quote: %+v", q)
	}
	r.checkRouter(t, q.Quote)
	for range 3 {
		p := liveTool[service.SwapPreparation](t, session, "prepare_swap", map[string]any{
			"chainId": r.id, "from": publicOwner, "slippageBps": 50, "quote": q.Quote,
		})
		if p.ChainID != r.id || p.Quote.ChainID != r.id || p.From != common.HexToAddress(publicOwner).Hex() || p.SlippageBps != 50 ||
			p.Quote.TokenIn != in || p.Quote.TokenOut != out || p.Quote.AmountIn != q.Quote.AmountIn || p.Quote.AmountOut != q.Quote.AmountOut {
			t.Fatalf("unexpected preview: %+v", p)
		}
		if !reflect.DeepEqual(p.Quote, q.Quote) {
			r.checkRouter(t, p.Quote)
		}
		if (p.Status == "quote_updated") != (p.Quote.QuotedAmount != q.Quote.QuotedAmount) {
			t.Fatalf("inconsistent recheck: was %s, now %+v", q.Quote.QuotedAmount, p)
		}
		if p.Status != "quote_updated" {
			return p
		}
		if p.WalletRequest != nil {
			t.Fatal("changed quote produced a wallet request")
		}
		q = p.SwapQuoteResult // Simulate accepting the updated quote for a read-only preview.
	}
	t.Fatal("quote changed on three consecutive rechecks")
	return service.SwapPreparation{}
}

func units(t *testing.T, amount string) *big.Int {
	t.Helper()
	v, ok := new(big.Int).SetString(amount, 10)
	if !ok || v.Sign() < 0 {
		t.Fatalf("invalid minimum units %q", amount)
	}
	return v
}

func abiArgs(t *testing.T, inputs ...string) abi.Arguments {
	t.Helper()
	var args abi.Arguments
	for _, kind := range inputs {
		typ, err := abi.NewType(kind, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		args = append(args, abi.Argument{Type: typ})
	}
	return args
}

func routerPath(t *testing.T, q service.SwapQuote, wcfx common.Address) []common.Address {
	t.Helper()
	endpoint := func(token string) common.Address {
		if token == "CFX" {
			return wcfx
		}
		return common.HexToAddress(token)
	}
	var path []common.Address
	for _, token := range q.Path {
		path = append(path, common.HexToAddress(token))
	}
	if len(path) < 2 || len(path) > 4 || path[0] != endpoint(q.TokenIn) || path[len(path)-1] != endpoint(q.TokenOut) {
		t.Fatalf("invalid route: %+v", q)
	}
	return path
}

// The MCP quote exposes the two endpoints. Independently read the full Router
// array and compare every intermediate amount with a separate single-hop call.
func (r readOnlyRPC) checkRouter(t *testing.T, q service.SwapQuote) {
	t.Helper()
	d, _ := swappi.DeploymentFor(r.id)
	name, fixed, quoted := "getAmountsOut", q.AmountIn, len(q.Path)-1
	if q.AmountOut != "" {
		name, fixed, quoted = "getAmountsIn", q.AmountOut, 0
	}
	path := routerPath(t, q, d.WCFX)
	method := abi.NewMethod(name, name, abi.Function, "view", true, false, abiArgs(t, "uint256", "address[]"), abiArgs(t, "uint256[]"))
	block := rpc.BlockNumberOrHashWithHash(common.HexToHash(q.BlockHash), true)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	read := func(amount *big.Int, path []common.Address) []*big.Int {
		args, err := method.Inputs.Pack(amount, path)
		if err != nil {
			t.Fatal(err)
		}
		call := map[string]string{"to": d.Router.Hex(), "data": hexutil.Encode(append(method.ID, args...))}
		var result hexutil.Bytes
		if err := r.Call(ctx, r.id, "eth_call", &result, call, block); err != nil {
			t.Fatalf("independent %s at %s failed (%T)", name, q.BlockHash, err)
		}
		decoded, err := method.Outputs.Unpack(result)
		if err != nil || len(decoded) != 1 || len(decoded[0].([]*big.Int)) != len(path) {
			t.Fatalf("invalid %s amounts: %x", name, result)
		}
		return decoded[0].([]*big.Int)
	}
	amounts := read(units(t, fixed), path)
	if amounts[quoted].String() != q.QuotedAmount || amounts[len(path)-1-quoted].String() != fixed {
		t.Fatalf("Router amounts %v differ from quote %+v", amounts, q)
	}
	if len(path) > 2 {
		for i := range len(path) - 1 {
			index := i
			if q.AmountOut != "" {
				index++
			}
			if pair := read(amounts[index], path[i:i+2]); !reflect.DeepEqual(pair, amounts[i:i+2]) {
				t.Fatalf("hop %d amounts %v differ from full path %v", i, pair, amounts)
			}
		}
	}
	t.Logf("chainId=%d block=%s hash=%s %s path=%v amounts=%v", r.id, q.BlockNumber, q.BlockHash, name, q.Path, amounts)
}

func checkSwapPreview(t *testing.T, p service.SwapPreparation, method string) {
	t.Helper()
	q, wallet, balance, fee := p.Quote, p.WalletRequest, p.BalanceCheck, p.FeeEstimate
	if p.Status != "ready" || wallet == nil || wallet.Method != "eth_sendTransaction" || len(wallet.Params) != 1 ||
		p.Deadline != p.QuotedAt+1800 || balance == nil || !balance.Sufficient || fee == nil {
		t.Fatalf("public account not ready: %+v", p)
	}
	d, _ := swappi.DeploymentFor(p.ChainID)
	tx := wallet.Params[0]
	// 50 bps permits a whole-unit loss of floor(quoted / 200) in either mode.
	quoted := units(t, q.QuotedAmount)
	delta := new(big.Int).Quo(quoted, big.NewInt(200))
	fixed, limit := q.AmountIn, new(big.Int).Sub(quoted, delta)
	in, out, pay, receive := fixed, q.QuotedAmount, fixed, limit.String()
	if q.AmountOut != "" {
		fixed, limit = q.AmountOut, new(big.Int).Add(quoted, delta)
		in, out, pay, receive = q.QuotedAmount, fixed, limit.String(), fixed
	}
	if p.AmountIn != in || p.AmountOut != out || (q.AmountIn != "" && p.AmountOutMin != receive) || (q.AmountOut != "" && p.AmountInMax != pay) {
		t.Fatalf("unexpected slippage limits: %+v", p)
	}
	value := new(big.Int)
	path := routerPath(t, q, d.WCFX)
	types := []string{"uint256", "uint256", "address[]", "address", "uint256"}
	want := []any{units(t, fixed), limit, path, common.HexToAddress(publicOwner), new(big.Int).SetUint64(p.Deadline)}
	if q.TokenIn == "CFX" {
		value = units(t, pay)
		types, want = types[1:], want[1:]
		want[0] = units(t, receive)
		if tx.Value != hexutil.EncodeBig(value) || p.CurrentAllowance != "" || p.RequiredAllowance != "" {
			t.Fatalf("unexpected native payment: %+v", p)
		}
	} else if tx.Value != "" || balance.TokenRequired != pay || p.RequiredAllowance != pay ||
		units(t, balance.TokenBalance).Cmp(units(t, pay)) < 0 || units(t, p.CurrentAllowance).Cmp(units(t, pay)) < 0 {
		t.Fatalf("unexpected token payment: %+v", p)
	}
	required := new(big.Int).Add(value, units(t, fee.ReservedFee))
	if units(t, fee.Gas).Sign() <= 0 || units(t, fee.GasPrice).Sign() <= 0 || units(t, fee.ReservedFee).Sign() <= 0 ||
		balance.Required != required.String() || units(t, balance.Balance).Cmp(required) < 0 {
		t.Fatalf("invalid balance or fee: %+v %+v", balance, fee)
	}
	m := abi.NewMethod(method, method, abi.Function, "", false, false, abiArgs(t, types...), nil)
	raw, err := hexutil.Decode(tx.Data)
	if err != nil || len(raw) < 4 || !bytes.Equal(raw[:4], m.ID) || tx.From != p.From || tx.To != d.Router.Hex() {
		t.Fatalf("unexpected wallet transaction for %s: %+v", method, tx)
	}
	args, err := m.Inputs.Unpack(raw[4:])
	if err != nil || !reflect.DeepEqual(args, want) {
		t.Fatalf("%s args=%v want=%v err=%v", method, args, want, err)
	}
	t.Logf("ready block=%s %s in=%s out=%s limit=%s deadline=%d balance=%+v allowance=%s fee=%+v warnings=%v",
		q.BlockNumber, method, in, out, limit, p.Deadline, *balance, p.CurrentAllowance, *fee, p.Warnings)
}
