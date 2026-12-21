package service

import (
	"context"
	"errors"
	"math/big"
	"strings"
	"time"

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
	if err := s.checkTokenContract(ctx, chainID, token); err != nil {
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
	if err := s.checkTokenContract(ctx, chainID, token); err != nil {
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
		if errors.Is(estimateErr, errCannotEstimateGas) && currentAllowance.Sign() > 0 && targetAllowance.Sign() > 0 {
			zeroData, encodeErr := encodeERC20Approve(spender, big.NewInt(0))
			if encodeErr == nil {
				zeroTx := evmTransaction{From: owner.Hex(), To: token.Hex(), Data: zeroData}
				var zeroGasRaw string
				if callErr := s.source.Call(ctx, chainID, "eth_estimateGas", &zeroGasRaw, zeroTx); callErr == nil {
					if _, parseErr := parseQuantity(zeroGasRaw, "gas estimate"); parseErr == nil {
						return ApprovalPreparation{}, errors.New("allowance must be reset to zero before setting a new non-zero amount")
					}
				}
			}
		}
		return ApprovalPreparation{}, errors.New("cannot estimate ERC-20 approval gas")
	}
	native, err := nativeBalance(ctx, s.source, chainID, owner)
	if err != nil {
		return ApprovalPreparation{}, err
	}
	if native.Cmp(reservedFee) < 0 {
		return ApprovalPreparation{}, errors.New("insufficient CFX balance for network fee")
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

func (s *ApprovalService) checkTokenContract(ctx context.Context, chainID int, token common.Address) error {
	var code string
	if err := s.source.Call(ctx, chainID, "eth_getCode", &code, token.Hex(), "latest"); err != nil {
		return errors.New("cannot read token contract")
	}
	code = strings.TrimSpace(code)
	bytecode, err := hexutil.Decode(code)
	if err != nil {
		return errors.New("cannot read token contract")
	}
	if len(bytecode) == 0 {
		return errors.New("token contract does not exist")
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
		return nil, errors.New("cannot read ERC-20 allowance")
	}
	allowance, err := parseQuantity(raw, "ERC-20 allowance")
	if err != nil {
		return nil, errors.New("cannot read ERC-20 allowance")
	}
	return allowance, nil
}
