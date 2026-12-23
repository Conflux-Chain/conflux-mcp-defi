package service

import (
	"bytes"
	"context"
	"errors"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

type ApprovalService struct {
	source infrarpc.Caller
	now    func() time.Time
}

type ERC20Allowance struct {
	ChainID   int    `json:"chainId"`
	Owner     string `json:"owner"`
	Token     string `json:"token"`
	Spender   string `json:"spender"`
	Allowance string `json:"allowance"`
	QueriedAt string `json:"queriedAt"`
}

type ApprovalPreparation struct {
	ChainID          int                 `json:"chainId"`
	Owner            string              `json:"owner"`
	Token            string              `json:"token"`
	Spender          string              `json:"spender"`
	CurrentAllowance string              `json:"currentAllowance"`
	TargetAllowance  string              `json:"targetAllowance"`
	FeeEstimate      TransferFeeEstimate `json:"feeEstimate"`
	WalletRequest    WalletRequest       `json:"walletRequest"`
	QueriedAt        string              `json:"queriedAt"`
}

func NewApprovalService(source infrarpc.Caller) *ApprovalService {
	return &ApprovalService{source: source, now: time.Now}
}

func (s *ApprovalService) GetERC20Allowance(ctx context.Context, chainID int, owner, token, spender common.Address) (ERC20Allowance, error) {
	if err := validateApprovalAddresses(chainID, owner, token, spender); err != nil {
		return ERC20Allowance{}, err
	}
	if s == nil || s.source == nil {
		return ERC20Allowance{}, errors.New("RPC source is unavailable")
	}
	if err := checkTokenContract(ctx, s.source, chainID, token); err != nil {
		return ERC20Allowance{}, err
	}
	allowance, err := s.readERC20Allowance(ctx, chainID, owner, token, spender)
	if err != nil {
		return ERC20Allowance{}, err
	}
	return ERC20Allowance{
		ChainID: chainID, Owner: owner.Hex(), Token: token.Hex(), Spender: spender.Hex(),
		Allowance: allowance.String(), QueriedAt: s.now().UTC().Format(time.RFC3339Nano),
	}, nil
}

func (s *ApprovalService) PrepareERC20Approval(ctx context.Context, chainID int, owner, token, spender common.Address, targetAllowance *big.Int) (ApprovalPreparation, error) {
	if err := validateApprovalAddresses(chainID, owner, token, spender); err != nil {
		return ApprovalPreparation{}, err
	}
	if targetAllowance == nil || targetAllowance.Sign() < 0 {
		return ApprovalPreparation{}, errors.New("amount must be a non-negative integer")
	}
	if s == nil || s.source == nil {
		return ApprovalPreparation{}, errors.New("RPC source is unavailable")
	}
	if err := checkTokenContract(ctx, s.source, chainID, token); err != nil {
		return ApprovalPreparation{}, err
	}
	currentAllowance, err := s.readERC20Allowance(ctx, chainID, owner, token, spender)
	if err != nil {
		return ApprovalPreparation{}, err
	}
	data, err := encodeERC20Approve(spender, targetAllowance)
	if err != nil {
		return ApprovalPreparation{}, errors.New("cannot encode ERC-20 approval")
	}
	tx := evmTransaction{From: owner.Hex(), To: token.Hex(), Data: data}
	gas, gasPrice, reservedFee, estimateErr := estimateFee(ctx, s.source, chainID, tx)
	if estimateErr != nil {
		var revert *infrarpc.RevertError
		if currentAllowance.Sign() > 0 && targetAllowance.Sign() > 0 && currentAllowance.Cmp(targetAllowance) != 0 && errors.As(estimateErr, &revert) {
			return ApprovalPreparation{}, s.adjustmentError(ctx, chainID, tx, spender, revert.Data)
		}
		return ApprovalPreparation{}, feeError(estimateErr)
	}
	native, err := nativeBalance(ctx, s.source, chainID, owner)
	if err != nil {
		return ApprovalPreparation{}, errReadCFX
	}
	if err := feeShortfall(reservedFee, native); err != nil {
		return ApprovalPreparation{}, err
	}
	return ApprovalPreparation{
		ChainID: chainID, Owner: owner.Hex(), Token: token.Hex(), Spender: spender.Hex(),
		CurrentAllowance: currentAllowance.String(), TargetAllowance: targetAllowance.String(),
		FeeEstimate:   TransferFeeEstimate{Gas: gas.String(), GasPrice: gasPrice.String(), ReservedFee: reservedFee.String()},
		WalletRequest: WalletRequest{Method: "eth_sendTransaction", Params: []WalletTransaction{{From: owner.Hex(), To: token.Hex(), Data: data}}},
		QueriedAt:     s.now().UTC().Format(time.RFC3339Nano),
	}, nil
}

func validateApprovalAddresses(chainID int, owner, token, spender common.Address) error {
	if chainID != MainnetChainID && chainID != TestnetChainID {
		return errors.New("unsupported chainId")
	}
	if owner == (common.Address{}) {
		return errors.New("owner address cannot be zero")
	}
	if token == (common.Address{}) {
		return errors.New("token address cannot be zero")
	}
	if spender == (common.Address{}) {
		return errors.New("spender address cannot be zero")
	}
	return nil
}

func (s *ApprovalService) readERC20Allowance(ctx context.Context, chainID int, owner, token, spender common.Address) (*big.Int, error) {
	data, err := encodeERC20Allowance(owner, spender)
	if err != nil {
		return nil, errors.New("cannot encode ERC-20 allowance query")
	}
	var raw string
	call := evmTransaction{From: owner.Hex(), To: token.Hex(), Data: data}
	if err := s.source.Call(ctx, chainID, "eth_call", &raw, call, "latest"); err != nil {
		return nil, errReadAllowance
	}
	amount, err := decodeERC20Uint256(raw, "allowance")
	if err != nil {
		return nil, errReadAllowance
	}
	return amount, nil
}

func (s *ApprovalService) adjustmentError(ctx context.Context, chainID int, tx evmTransaction, spender common.Address, data []byte) error {
	if err := approvalRevert(data); err != nil {
		return err
	}
	// An empty or unrecognized revert alone cannot establish a reset rule.
	// Simulate a zero approval with the same owner, token and spender.
	zero, err := encodeERC20Approve(spender, new(big.Int))
	if err != nil {
		return feeError(errCannotEstimateGas)
	}
	tx.Data = zero
	var raw string
	if err := s.source.Call(ctx, chainID, "eth_call", &raw, tx, "latest"); err == nil {
		value, err := decodeERC20Uint256(raw, "approval result")
		if err == nil && value.Cmp(big.NewInt(1)) == 0 {
			return preparationError("The token rejected the change. You may need to revoke the allowance first. Check the token rules before proceeding.")
		}
	}
	return preparationError("The token rejected the change and the zero-allowance simulation could not be verified. Please retry.")
}

// approvalRevert returns nil only for a confirmed revert with no known cause.
// Never quote a token's untrusted revert message in a tool response.
func approvalRevert(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	const invalid = preparationError("Cannot verify why the token rejected the allowance change. Please retry.")
	if len(data) < 4 || (len(data)-4)%32 != 0 {
		return invalid
	}
	switch hexutil.Encode(data[:4]) {
	case "0x4e487b71": // Panic(uint256)
		if len(data) != 36 {
			return invalid
		}
		return preparationError("The token contract failed during approval. Check the token contract before retrying.")
	case "0x94280d62": // ERC20InvalidSpender(address)
		if len(data) != 36 || !bytes.Equal(data[4:16], make([]byte, 12)) {
			return invalid
		}
		return preparationError("The token rejected the spender. Check the spender address.")
	case "0x08c379a0": // Error(string)
		reason, err := abi.UnpackRevert(data)
		if err != nil {
			return invalid
		}
		// UnpackRevert alone permits trailing bytes and non-canonical offsets.
		stringType, _ := abi.NewType("string", "", nil)
		packed, err := (abi.Arguments{{Type: stringType}}).Pack(reason)
		if err != nil || !bytes.Equal(packed, data[4:]) {
			return invalid
		}
		switch reason {
		case "ERC20: reset allowance to zero first", "allowance must be reset to zero before setting a new non-zero amount":
			return preparationError("You must revoke the existing allowance first. Confirm it is zero with get_erc20_allowance before setting the new amount.")
		case "ERC20: approve to the zero address":
			return preparationError("The token rejected the spender. Check the spender address.")
		case "Pausable: paused":
			return preparationError("The token contract is paused. Retry when approvals resume.")
		}
	}
	return nil
}
