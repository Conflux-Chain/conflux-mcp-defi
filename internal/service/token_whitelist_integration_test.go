//go:build integration

package service_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rpc"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

const metadataABI = `[
	{"type":"function","name":"name","inputs":[],"outputs":[{"type":"string"}]},
	{"type":"function","name":"symbol","inputs":[],"outputs":[{"type":"string"}]},
	{"type":"function","name":"decimals","inputs":[],"outputs":[{"type":"uint8"}]}
]`

func TestOnChainWhitelist(t *testing.T) {
	contract, err := abi.JSON(strings.NewReader(metadataABI))
	if err != nil {
		t.Fatal(err)
	}
	for _, network := range []struct {
		chainID int
		url     string
	}{
		{1030, "https://evm.confluxrpc.com"},
		{71, "https://evmtestnet.confluxrpc.com"},
	} {
		t.Run(fmt.Sprint(network.chainID), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			client, err := rpc.DialContext(ctx, network.url)
			if err != nil {
				t.Fatalf("unverified: %v", err)
			}
			defer client.Close()
			var chain, block hexutil.Uint64
			if err := client.CallContext(ctx, &chain, "eth_chainId"); err != nil {
				t.Fatalf("unverified: eth_chainId: %v", err)
			}
			if uint64(chain) != uint64(network.chainID) {
				t.Fatalf("wrong chainId %d, want %d", chain, network.chainID)
			}
			if err := client.CallContext(ctx, &block, "eth_blockNumber"); err != nil {
				t.Fatalf("unverified: eth_blockNumber: %v", err)
			}
			tokens, err := service.ListWhitelistedTokens(network.chainID)
			if err != nil || len(tokens) == 0 {
				t.Fatalf("missing whitelist: %v", err)
			}
			t.Logf("chainId=%d block=%d contracts=%d", chain, block, len(tokens))
			for _, token := range tokens {
				t.Run(token.Symbol+"_"+token.Address, func(t *testing.T) {
					verifyToken(t, ctx, client, contract, block, token)
				})
			}
		})
	}
}

func verifyToken(t *testing.T, ctx context.Context, client *rpc.Client, contract abi.ABI, block hexutil.Uint64, token service.Token) {
	t.Helper()
	var code hexutil.Bytes
	batch := []rpc.BatchElem{
		{Method: "eth_getCode", Args: []any{token.Address, block}, Result: &code},
	}
	fields := []struct {
		method string
		want   any
	}{
		{"name", token.Name},
		{"symbol", token.Symbol},
		{"decimals", token.Decimals},
	}
	for _, f := range fields {
		call := map[string]any{"to": token.Address, "data": hexutil.Bytes(contract.Methods[f.method].ID)}
		batch = append(batch, rpc.BatchElem{Method: "eth_call", Args: []any{call, block}, Result: new(hexutil.Bytes)})
	}
	if err := client.BatchCallContext(ctx, batch); err != nil {
		t.Fatalf("unverified: %v", err)
	}
	for _, result := range batch {
		if result.Error != nil {
			t.Fatalf("unverified: %s: %v", result.Method, result.Error)
		}
	}
	if len(code) == 0 {
		t.Fatal("no contract code")
	}
	for i, field := range fields {
		data := *batch[i+1].Result.(*hexutil.Bytes)
		got, err := contract.Unpack(field.method, data)
		if err != nil || len(got) != 1 || got[0] != field.want {
			t.Errorf("%s: got %v, error %v, want %v", field.method, got, err, field.want)
		}
	}
}
