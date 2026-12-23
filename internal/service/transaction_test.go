package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

func TestSimulateERC20(t *testing.T) {
	one := fmt.Sprintf("0x%064x", 1)
	for _, tc := range []struct{ raw, hint string }{
		{one, ""},
		{fmt.Sprintf("0x%064x", 0), "returned false"},
		{fmt.Sprintf("0x%064x", 2), "Cannot verify"},
		{"0x", "Cannot verify"}, {"0x01", "Cannot verify"},
		{one + "00", "Cannot verify"}, {one[:65] + "z", "Cannot verify"},
		{"0x1" + strings.Repeat("0", 62) + "1", "Cannot verify"},
	} {
		s := &fakeTransferRPC{}
		setRPCResponse(t, s, "eth_call", tc.raw)
		err := simulateERC20(t.Context(), s, 71, evmTransaction{})
		if (err == nil) != (tc.hint == "") || (err != nil && !strings.Contains(PublicPreparationError(err).Error(), tc.hint)) {
			t.Errorf("result %q: got %v, want %q", tc.raw, err, tc.hint)
		}
	}
}

func TestSimulateERC20ErrorEvidence(t *testing.T) {
	revert := &infrarpc.RevertError{Data: []byte{1, 2, 3, 4}}
	for _, fault := range []error{revert, errors.New("sensitive execution reverted"), context.DeadlineExceeded, context.Canceled} {
		source := &fakeTransferRPC{methodErrors: map[string]error{"eth_call": fault}}
		err := simulateERC20(t.Context(), source, 1030, evmTransaction{})
		if err == nil || errors.Is(err, revert) != (fault == revert) {
			t.Fatalf("wrong classification of %v: %v", fault, err)
		}
		if fault != revert {
			msg := PublicPreparationError(err).Error()
			if !strings.Contains(msg, "simulation") || !strings.Contains(msg, "retry") || strings.Contains(msg, "sensitive") {
				t.Fatal(msg)
			}
		}
	}
}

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

func TestEstimateFeeRejectsInvalidGasAndPrice(t *testing.T) {
	for _, raw := range []string{"0x", "0x0", "0x01", "0x+1", "0x1" + strings.Repeat("0", 64)} {
		for _, price := range []bool{false, true} {
			s := &fakeTransferRPC{gas: "0x5208", gasPrice: "0x2"}
			if price {
				s.gasPrice = raw
			} else {
				s.gas = raw
			}
			_, _, fee, err := estimateFee(t.Context(), s, 1030, evmTransaction{})
			if err == nil || fee != nil || price != strings.Contains(err.Error(), "gas price") {
				t.Errorf("price=%v raw=%s fee=%v error=%v", price, raw, fee, err)
			}
		}
	}
}

func TestEstimateFeePreservesRevert(t *testing.T) {
	source := &fakeTransferRPC{methodErrors: map[string]error{
		"eth_estimateGas": &infrarpc.RevertError{Data: []byte{1, 2, 3, 4}},
	}}
	_, _, _, err := estimateFee(t.Context(), source, 1030, evmTransaction{})
	var r *infrarpc.RevertError
	if !errors.Is(err, errCannotEstimateGas) || !errors.As(err, &r) || !bytes.Equal(r.Data, []byte{1, 2, 3, 4}) {
		t.Fatal(err)
	}
}

func TestNativeBalanceRejectsInvalidQuantity(t *testing.T) {
	source := &fakeTransferRPC{balance: "0x"}
	_, err := nativeBalance(context.Background(), source, MainnetChainID, common.HexToAddress("0x1111111111111111111111111111111111111111"))
	if err == nil || !strings.Contains(err.Error(), "CFX balance is invalid") {
		t.Fatalf("got %v, want sanitized invalid CFX balance error", err)
	}
}

func TestNativeBalanceMalformedIsNotZero(t *testing.T) {
	for _, raw := range []string{"0x00", "0x+1", "0x1" + strings.Repeat("0", 64)} {
		balance, err := nativeBalance(t.Context(), &fakeTransferRPC{balance: raw}, 71, common.HexToAddress("0x1"))
		if err == nil || balance != nil {
			t.Errorf("accepted malformed balance %q", raw)
		}
	}
}

func TestTransferPublicErrorsDoNotEchoWrappedData(t *testing.T) {
	err := fmt.Errorf("sensitive: %w", errReadToken)
	for _, tc := range []struct {
		err  error
		want string
	}{{err, "ERC-20 balance"}, {errors.New("sensitive"), "retry"}} {
		safe := PublicPreparationError(tc.err)
		if safe == nil || strings.Contains(safe.Error(), "sensitive") || !strings.Contains(safe.Error(), tc.want) {
			t.Fatal(safe)
		}
	}
}

func TestTransferApprovalRejectAmountsBeyondUint256(t *testing.T) {
	s, owner, token, spender := approvalFixture()
	amount := new(big.Int).Lsh(big.NewInt(1), 256)
	ts := NewTransferService(s)
	_, cfxErr := ts.PrepareCFXTransfer(t.Context(), 1030, owner, spender, amount)
	_, tokenErr := ts.PrepareERC20Transfer(t.Context(), 1030, owner, spender, token, amount)
	out, approvalErr := NewApprovalService(s).PrepareERC20Approval(t.Context(), 1030, owner, token, spender, amount)
	for _, err := range []error{cfxErr, tokenErr, approvalErr} {
		if err == nil || !strings.Contains(err.Error(), "uint256") {
			t.Errorf("expected uint256 error, got %v", err)
		}
	}
	if len(s.calls) != 0 || out.WalletRequest.Method != "" {
		t.Fatalf("overflow caused RPC or wallet request: %v %s", s.calls, out.WalletRequest.Method)
	}
}
