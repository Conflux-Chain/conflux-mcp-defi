package service

import (
	"context"
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

type fakeTransferRPC struct {
	calls    []string
	balance  string
	token    string
	code     string
	gas      string
	gasPrice string
	err      error
	args     map[string][]any
}

func (f *fakeTransferRPC) Call(_ context.Context, _ int, method string, result any, args ...any) error {
	f.calls = append(f.calls, method)
	if f.args == nil {
		f.args = make(map[string][]any)
	}
	f.args[method] = args
	if f.err != nil {
		return f.err
	}
	var value string
	switch method {
	case "eth_getBalance":
		value = f.balance
	case "eth_getCode":
		value = f.code
	case "eth_call":
		value = f.token
	case "eth_estimateGas":
		value = f.gas
	case "eth_gasPrice":
		value = f.gasPrice
	default:
		return errors.New("unexpected method " + method)
	}
	target, ok := result.(*string)
	if !ok {
		return errors.New("result must be *string")
	}
	*target = value
	return nil
}

func TestPrepareERC20TransferBuildsStandardTransferRequest(t *testing.T) {
	source := &fakeTransferRPC{balance: "0x100000", token: "0x2000", code: "0x6000", gas: "0xea60", gasPrice: "0x2"}
	service := NewTransferService(source)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0x3333333333333333333333333333333333333333")

	preparation, err := service.PrepareERC20Transfer(context.Background(), MainnetChainID, from, to, token, big.NewInt(1000))
	if err != nil {
		t.Fatal(err)
	}
	if preparation.AssetKind != "erc20" || preparation.Token != token.Hex() || preparation.Amount != "1000" {
		t.Fatalf("unexpected asset or amount: %+v", preparation)
	}
	if preparation.FeeEstimate.ReservedFee != "144000" {
		t.Fatalf("unexpected fee estimate: %+v", preparation.FeeEstimate)
	}
	if len(preparation.WalletRequest.Params) != 1 {
		t.Fatalf("unexpected wallet request: %+v", preparation.WalletRequest)
	}
	transaction := preparation.WalletRequest.Params[0]
	if transaction.From != from.Hex() || transaction.To != token.Hex() || transaction.Value != "" || !strings.HasPrefix(transaction.Data, "0xa9059cbb") {
		t.Fatalf("unexpected ERC-20 transaction: %+v", transaction)
	}
}

func TestPrepareERC20TransferRejectsInsufficientTokenBalance(t *testing.T) {
	source := &fakeTransferRPC{balance: "0x100000", token: "0x3e7", code: "0x6000", gas: "0xea60", gasPrice: "0x2"}
	service := NewTransferService(source)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0x3333333333333333333333333333333333333333")

	_, err := service.PrepareERC20Transfer(context.Background(), MainnetChainID, from, to, token, big.NewInt(1000))
	if err == nil || !strings.Contains(err.Error(), "insufficient ERC-20 balance") {
		t.Fatalf("got %v, want insufficient ERC-20 balance", err)
	}
}

func TestPrepareERC20TransferRejectsNonContract(t *testing.T) {
	source := &fakeTransferRPC{balance: "0x100000", token: "0x2000", code: "0x", gas: "0xea60", gasPrice: "0x2"}
	service := NewTransferService(source)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0x3333333333333333333333333333333333333333")

	_, err := service.PrepareERC20Transfer(context.Background(), MainnetChainID, from, to, token, big.NewInt(1000))
	if err == nil || !strings.Contains(err.Error(), "token contract") {
		t.Fatalf("got %v, want token contract error", err)
	}
}

func TestPrepareCFXTransferBuildsWalletRequest(t *testing.T) {
	source := &fakeTransferRPC{balance: "0x186a0", gas: "0x5208", gasPrice: "0x2"}
	service := NewTransferService(source)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")

	preparation, err := service.PrepareCFXTransfer(context.Background(), MainnetChainID, from, to, big.NewInt(1000))
	if err != nil {
		t.Fatal(err)
	}
	if preparation.WalletRequest.Method != "eth_sendTransaction" || len(preparation.WalletRequest.Params) != 1 {
		t.Fatalf("unexpected wallet request: %+v", preparation.WalletRequest)
	}
	transaction := preparation.WalletRequest.Params[0]
	if transaction.From != from.Hex() || transaction.To != to.Hex() || transaction.Value != "0x3e8" || transaction.Data != "" {
		t.Fatalf("unexpected transaction: %+v", transaction)
	}
	if preparation.Amount != "1000" || preparation.FeeEstimate.ReservedFee != "50400" {
		t.Fatalf("unexpected amount or fee: %+v", preparation)
	}
	if len(source.calls) != 3 || source.calls[0] != "eth_getBalance" || source.calls[1] != "eth_estimateGas" || source.calls[2] != "eth_gasPrice" {
		t.Fatalf("unexpected RPC calls: %v", source.calls)
	}
}

func TestPrepareCFXTransferRejectsInsufficientBalance(t *testing.T) {
	source := &fakeTransferRPC{balance: "0x100", gas: "0x5208", gasPrice: "0x2"}
	service := NewTransferService(source)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")

	_, err := service.PrepareCFXTransfer(context.Background(), MainnetChainID, from, to, big.NewInt(1000))
	if err == nil || !strings.Contains(err.Error(), "insufficient CFX balance") {
		t.Fatalf("got %v, want insufficient CFX balance", err)
	}
}

func TestPrepareCFXTransferAllReservesFeeAndDelegatesExactPreparation(t *testing.T) {
	source := &fakeTransferRPC{balance: "0xf4240", gas: "0x5208", gasPrice: "0x2"}
	service := NewTransferService(source)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")

	preparation, err := service.PrepareCFXTransferAll(context.Background(), MainnetChainID, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if preparation.Requested != "all" || preparation.Amount != "949600" {
		t.Fatalf("unexpected all-transfer amounts: %+v", preparation)
	}
	if preparation.WalletRequest.Params[0].Value != "0xe7d60" {
		t.Fatalf("unexpected wallet value: %+v", preparation.WalletRequest.Params[0])
	}
	if len(source.calls) != 8 {
		t.Fatalf("all transfer must calculate and revalidate exact amount, calls=%v", source.calls)
	}
}

func TestPrepareCFXTransferAllRejectsBalanceThatCannotCoverFee(t *testing.T) {
	source := &fakeTransferRPC{balance: "0xc350", gas: "0x5208", gasPrice: "0x2"}
	service := NewTransferService(source)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")

	_, err := service.PrepareCFXTransferAll(context.Background(), MainnetChainID, from, to)
	if err == nil || !strings.Contains(err.Error(), "insufficient CFX balance") {
		t.Fatalf("got %v, want insufficient CFX balance", err)
	}
}

func TestPrepareCFXTransferRejectsInvalidArgumentsBeforeRPC(t *testing.T) {
	for _, tc := range []struct {
		name  string
		chain int
		from  common.Address
		to    common.Address
		value *big.Int
		want  string
	}{
		{"unsupported chain", 1, common.HexToAddress("0x1111111111111111111111111111111111111111"), common.HexToAddress("0x2222222222222222222222222222222222222222"), big.NewInt(1), "unsupported chainId"},
		{"zero sender", MainnetChainID, common.Address{}, common.HexToAddress("0x2222222222222222222222222222222222222222"), big.NewInt(1), "sender address"},
		{"zero recipient", MainnetChainID, common.HexToAddress("0x1111111111111111111111111111111111111111"), common.Address{}, big.NewInt(1), "recipient address"},
		{"nil value", MainnetChainID, common.HexToAddress("0x1111111111111111111111111111111111111111"), common.HexToAddress("0x2222222222222222222222222222222222222222"), nil, "amount"},
		{"negative value", MainnetChainID, common.HexToAddress("0x1111111111111111111111111111111111111111"), common.HexToAddress("0x2222222222222222222222222222222222222222"), big.NewInt(-1), "amount"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := &fakeTransferRPC{balance: "0x100000", gas: "0x5208", gasPrice: "0x2"}
			_, err := NewTransferService(source).PrepareCFXTransfer(context.Background(), tc.chain, tc.from, tc.to, tc.value)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
			if len(source.calls) != 0 {
				t.Fatalf("invalid arguments must not call RPC, got %v", source.calls)
			}
		})
	}
}
