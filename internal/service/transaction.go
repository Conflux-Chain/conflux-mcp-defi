package service

import (
	"context"
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

const transferFeeSafetyNumerator = 120

var errCannotEstimateGas = errors.New("cannot estimate gas")

type evmTransaction struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Value string `json:"value,omitempty"`
	Data  string `json:"data,omitempty"`
}

func (tx evmTransaction) walletRequest() WalletRequest {
	return WalletRequest{Method: "eth_sendTransaction", Params: []WalletTransaction{WalletTransaction(tx)}}
}

func estimateFee(
	ctx context.Context,
	source infrarpc.Caller,
	chainID int,
	transaction evmTransaction,
) (gas, gasPrice, reservedFee *big.Int, err error) {
	if source == nil {
		return nil, nil, nil, errors.New("RPC source is unavailable")
	}
	var gasRaw string
	if err = source.Call(ctx, chainID, "eth_estimateGas", &gasRaw, transaction); err != nil {
		var revert *infrarpc.RevertError
		if errors.As(err, &revert) {
			return nil, nil, nil, fmt.Errorf("%w: %w", errCannotEstimateGas, revert)
		}
		return nil, nil, nil, errCannotEstimateGas
	}
	gas, err = hexutil.DecodeBig(gasRaw)
	if err != nil || gas.Sign() == 0 {
		return nil, nil, nil, errCannotEstimateGas
	}
	var gasPriceRaw string
	if err = source.Call(ctx, chainID, "eth_gasPrice", &gasPriceRaw); err != nil {
		return nil, nil, nil, errors.New("cannot read gas price")
	}
	gasPrice, err = hexutil.DecodeBig(gasPriceRaw)
	if err != nil || gasPrice.Sign() == 0 {
		return nil, nil, nil, errors.New("gas price is invalid")
	}
	rawFee := new(big.Int).Mul(gas, gasPrice)
	reservedFee = new(big.Int).Mul(rawFee, big.NewInt(transferFeeSafetyNumerator))
	reservedFee.Add(reservedFee, big.NewInt(99))
	reservedFee.Quo(reservedFee, big.NewInt(100))
	return gas, gasPrice, reservedFee, nil
}

func nativeBalance(
	ctx context.Context,
	source infrarpc.Caller,
	chainID int,
	owner common.Address,
) (*big.Int, error) {
	if source == nil {
		return nil, errors.New("RPC source is unavailable")
	}
	var raw string
	if err := source.Call(ctx, chainID, "eth_getBalance", &raw, owner.Hex(), "latest"); err != nil {
		return nil, errors.New("cannot read CFX balance")
	}
	balance, err := hexutil.DecodeBig(raw)
	if err != nil {
		return nil, errors.New("CFX balance is invalid")
	}
	return balance, nil
}

func checkTokenContract(ctx context.Context, source infrarpc.Caller, chainID int, token common.Address) error {
	var code string
	if err := source.Call(ctx, chainID, "eth_getCode", &code, token.Hex(), "latest"); err != nil {
		return errReadContract
	}
	if code == "0x" {
		return preparationError("There is no token contract at this address. Check token and chainId.")
	}
	bytecode, err := hexutil.Decode(code)
	if err != nil || len(bytecode) == 0 {
		return errReadContract
	}
	return nil
}

// Gas estimation does not check the boolean returned by transfer or approve.
func simulateAndEstimateERC20(ctx context.Context, source infrarpc.Caller, chainID int, tx evmTransaction) (gas, gasPrice, reservedFee *big.Int, err error) {
	if err := simulateERC20(ctx, source, chainID, tx); err != nil {
		return nil, nil, nil, err
	}
	return estimateFee(ctx, source, chainID, tx)
}

// simulateERC20 requires a canonical ABI true from transfer or approve.
// Preserve reverts for approval diagnostics without exposing the node's text.
func simulateERC20(ctx context.Context, source infrarpc.Caller, chainID int, tx evmTransaction) error {
	var raw string
	if err := source.Call(ctx, chainID, "eth_call", &raw, tx, "latest"); err != nil {
		var revert *infrarpc.RevertError
		if errors.As(err, &revert) {
			return revert
		}
		return preparationError("Cannot complete the ERC-20 simulation. Please retry.")
	}
	value, err := decodeERC20Uint256(raw, "simulation result")
	if err != nil || value.BitLen() > 1 {
		return preparationError("Cannot verify the ERC-20 simulation result. Check the token contract.")
	}
	if value.Sign() == 0 {
		return preparationError("The token returned false during simulation. Check the transaction details.")
	}
	return nil
}

// A single ERC-20 uint256 or bool occupies exactly one ABI word, even for zero.
func decodeERC20Uint256(raw, field string) (*big.Int, error) {
	var word [32]byte
	if err := hexutil.UnmarshalFixedText("uint256", []byte(raw), word[:]); err != nil {
		return nil, errors.New("cannot read ERC-20 " + field)
	}
	return new(big.Int).SetBytes(word[:]), nil
}

func parseQuantity(raw, name string) (*big.Int, error) {
	if len(raw) < 3 || raw[:2] != "0x" {
		return nil, errors.New(name + " is invalid")
	}
	value, ok := new(big.Int).SetString(raw[2:], 16)
	if !ok || value.Sign() < 0 {
		return nil, errors.New(name + " is invalid")
	}
	return value, nil
}
