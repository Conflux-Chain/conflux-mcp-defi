package service

import (
	"context"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func TestEstimateFeeUsesIntegerSafetyMargin(t *testing.T) {
	source := &fakeTransferRPC{gas: "0x5208", gasPrice: "0x2"}
	gas, gasPrice, reservedFee, err := estimateFee(context.Background(), source, MainnetChainID, evmTransaction{
		From: common.HexToAddress("0x1111111111111111111111111111111111111111").Hex(),
		To:   common.HexToAddress("0x2222222222222222222222222222222222222222").Hex(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if gas.String() != "21000" || gasPrice.String() != "2" || reservedFee.String() != "50400" {
		t.Fatalf("got gas=%s gasPrice=%s reservedFee=%s", gas, gasPrice, reservedFee)
	}
}

func TestNativeBalanceRejectsInvalidQuantity(t *testing.T) {
	source := &fakeTransferRPC{balance: "0x"}
	_, err := nativeBalance(context.Background(), source, MainnetChainID, common.HexToAddress("0x1111111111111111111111111111111111111111"))
	if err == nil || !strings.Contains(err.Error(), "CFX balance is invalid") {
		t.Fatalf("got %v, want sanitized invalid CFX balance error", err)
	}
}
