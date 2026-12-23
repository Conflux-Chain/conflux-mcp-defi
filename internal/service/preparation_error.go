package service

import (
	"errors"
	"fmt"
	"math/big"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

// Only promote local messages and validated values to preparationError.
type preparationError string

func (e preparationError) Error() string { return string(e) }

// PublicPreparationError strips any wrapping context before returning a tool error.
func PublicPreparationError(err error) error {
	if err == nil {
		return nil
	}
	var safe preparationError
	if errors.As(err, &safe) {
		return safe
	}
	return errors.New("Cannot complete this request. Please retry.")
}

const (
	errReadCFX       = preparationError("Cannot read CFX balance. Please retry.")
	errReadContract  = preparationError("Cannot read token contract code. Please retry.")
	errReadAllowance = preparationError("Cannot read ERC-20 allowance. Check the token contract and retry.")
	errReadToken     = preparationError("Cannot read ERC-20 balance. Check the token contract and retry.")
)

func validatePreparationAmount(amount *big.Int) error {
	if amount == nil || amount.Sign() < 0 || amount.BitLen() > 256 {
		return preparationError("Pass amount as a non-negative integer within the uint256 range.")
	}
	return nil
}

func erc20PreparationError(err error) error {
	var revert *infrarpc.RevertError
	if errors.As(err, &revert) {
		return preparationError("The token contract rejected the operation. Check the transaction details.")
	}
	var simulation preparationError
	if errors.As(err, &simulation) {
		return simulation
	}
	return feeError(err)
}

func feeError(err error) error {
	if errors.Is(err, errCannotEstimateGas) {
		return preparationError("Cannot estimate gas. Check the transaction details and retry.")
	}
	return preparationError("Cannot read a valid gas price. Please retry.")
}

func feeShortfall(fee, available *big.Int) error {
	if available.Cmp(fee) >= 0 {
		return nil
	}
	gap := new(big.Int).Sub(fee, available)
	return preparationError(fmt.Sprintf("Insufficient CFX for the network fee, short by %s Drip.", gap))
}

func transferableCFX(balance, fee *big.Int) (*big.Int, error) {
	if err := feeShortfall(fee, balance); err != nil {
		return nil, err
	}
	if balance.Cmp(fee) == 0 {
		return nil, preparationError("The network fee leaves no CFX to transfer.")
	}
	return new(big.Int).Sub(balance, fee), nil
}
