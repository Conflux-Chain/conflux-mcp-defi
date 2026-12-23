package service

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

type TransferService struct {
	source infrarpc.Caller
	now    func() time.Time
}

type TransferPreparation struct {
	ChainID       int                  `json:"chainId"`
	From          string               `json:"from"`
	To            string               `json:"to"`
	AssetKind     string               `json:"assetKind"`
	Token         string               `json:"token,omitempty"`
	Requested     string               `json:"requestedAmount"`
	Amount        string               `json:"amount"`
	BalanceCheck  TransferBalanceCheck `json:"balanceCheck"`
	FeeEstimate   TransferFeeEstimate  `json:"feeEstimate"`
	WalletRequest WalletRequest        `json:"walletRequest"`
	QueriedAt     string               `json:"queriedAt"`
}

type ERC20TransferPreparation struct {
	TransferPreparation
	IsWhitelisted bool `json:"isWhitelisted"`
}

type TransferBalanceCheck struct {
	Balance       string `json:"balance"`
	Required      string `json:"required"`
	TokenBalance  string `json:"tokenBalance,omitempty"`
	TokenRequired string `json:"tokenRequired,omitempty"`
	Sufficient    bool   `json:"sufficient"`
}

type TransferFeeEstimate struct {
	Gas         string `json:"gas"`
	GasPrice    string `json:"gasPrice"`
	ReservedFee string `json:"reservedFee"`
}

type WalletRequest struct {
	Method string              `json:"method"`
	Params []WalletTransaction `json:"params"`
}

type WalletTransaction struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Value string `json:"value,omitempty"`
	Data  string `json:"data,omitempty"`
}

func NewTransferService(source infrarpc.Caller) *TransferService {
	return &TransferService{source: source, now: time.Now}
}

func (s *TransferService) PrepareCFXTransfer(ctx context.Context, chainID int, from, to common.Address, value *big.Int) (TransferPreparation, error) {
	return s.prepareCFXTransfer(ctx, chainID, from, to, value, false)
}

func (s *TransferService) prepareCFXTransfer(ctx context.Context, chainID int, from, to common.Address, value *big.Int, all bool) (TransferPreparation, error) {
	if err := validateTransferAddresses(chainID, from, to); err != nil {
		return TransferPreparation{}, err
	}
	if err := validatePreparationAmount(value); err != nil {
		return TransferPreparation{}, err
	}
	if s == nil || s.source == nil {
		return TransferPreparation{}, errors.New("RPC source is unavailable")
	}
	balance, err := nativeBalance(ctx, s.source, chainID, from)
	if err != nil {
		return TransferPreparation{}, errReadCFX
	}
	estimateValue := value
	if balance.Cmp(value) < 0 {
		if !all {
			gap := new(big.Int).Sub(value, balance)
			return TransferPreparation{}, preparationError(fmt.Sprintf("Insufficient CFX for the transfer, short by %s Drip excluding the network fee.", gap))
		}
		// The candidate is stale. Recheck the zero-value fee for the error only.
		estimateValue = new(big.Int)
	}
	gas, gasPrice, reservedFee, err := s.estimateCFXFee(ctx, chainID, from, to, estimateValue)
	if err != nil {
		return TransferPreparation{}, feeError(err)
	}
	required := new(big.Int).Add(value, reservedFee)
	requested := value.String()
	if all {
		requested = "all"
		available, err := transferableCFX(balance, reservedFee)
		if err != nil {
			return TransferPreparation{}, err
		}
		if available.Cmp(value) < 0 {
			return TransferPreparation{}, preparationError("CFX balance or network fee changed. Retry to recalculate the transferable amount.")
		}
	} else if err := feeShortfall(reservedFee, new(big.Int).Sub(balance, value)); err != nil {
		return TransferPreparation{}, err
	}
	return TransferPreparation{
		ChainID:   chainID,
		From:      from.Hex(),
		To:        to.Hex(),
		AssetKind: "cfx",
		Requested: requested,
		Amount:    value.String(),
		BalanceCheck: TransferBalanceCheck{
			Balance:    balance.String(),
			Required:   required.String(),
			Sufficient: true,
		},
		FeeEstimate: TransferFeeEstimate{
			Gas:         gas.String(),
			GasPrice:    gasPrice.String(),
			ReservedFee: reservedFee.String(),
		},
		WalletRequest: WalletRequest{
			Method: "eth_sendTransaction",
			Params: []WalletTransaction{{
				From:  from.Hex(),
				To:    to.Hex(),
				Value: quantityHex(value),
			}},
		},
		QueriedAt: s.now().UTC().Format(time.RFC3339Nano),
	}, nil
}

func (s *TransferService) PrepareCFXTransferAll(ctx context.Context, chainID int, from, to common.Address) (TransferPreparation, error) {
	if err := validateTransferAddresses(chainID, from, to); err != nil {
		return TransferPreparation{}, err
	}
	if s == nil || s.source == nil {
		return TransferPreparation{}, errors.New("RPC source is unavailable")
	}
	balance, err := nativeBalance(ctx, s.source, chainID, from)
	if err != nil {
		return TransferPreparation{}, errReadCFX
	}
	_, _, reservedFee, err := s.estimateCFXFee(ctx, chainID, from, to, new(big.Int))
	if err != nil {
		return TransferPreparation{}, feeError(err)
	}
	candidate, err := transferableCFX(balance, reservedFee)
	if err != nil {
		return TransferPreparation{}, err
	}
	for i := 0; i < 3; i++ {
		_, _, nextFee, estimateErr := s.estimateCFXFee(ctx, chainID, from, to, candidate)
		if estimateErr != nil {
			return TransferPreparation{}, feeError(estimateErr)
		}
		next, err := transferableCFX(balance, nextFee)
		if err != nil {
			return TransferPreparation{}, err
		}
		if next.Cmp(candidate) == 0 {
			candidate = next
			break
		}
		candidate = next
	}
	return s.prepareCFXTransfer(ctx, chainID, from, to, candidate, true)
}

func (s *TransferService) PrepareERC20Transfer(ctx context.Context, chainID int, from, to, token common.Address, amount *big.Int) (ERC20TransferPreparation, error) {
	if err := validateTransferAddresses(chainID, from, to); err != nil {
		return ERC20TransferPreparation{}, err
	}
	if token == (common.Address{}) {
		return ERC20TransferPreparation{}, errors.New("token address cannot be zero")
	}
	if err := validatePreparationAmount(amount); err != nil {
		return ERC20TransferPreparation{}, err
	}
	if s == nil || s.source == nil {
		return ERC20TransferPreparation{}, errors.New("RPC source is unavailable")
	}
	if err := checkTokenContract(ctx, s.source, chainID, token); err != nil {
		return ERC20TransferPreparation{}, err
	}
	tokenBalance, err := erc20Balance(ctx, s.source, chainID, token, from)
	if err != nil {
		return ERC20TransferPreparation{}, errReadToken
	}
	if tokenBalance.Cmp(amount) < 0 {
		gap := new(big.Int).Sub(amount, tokenBalance)
		return ERC20TransferPreparation{}, preparationError(fmt.Sprintf("Insufficient ERC-20 balance for %s, short by %s minimum units. The CFX network fee has not been estimated.", token.Hex(), gap))
	}
	data, err := encodeERC20Transfer(to, amount)
	if err != nil {
		return ERC20TransferPreparation{}, errors.New("cannot encode ERC-20 transfer")
	}
	transaction := evmTransaction{From: from.Hex(), To: token.Hex(), Data: data}
	gas, gasPrice, reservedFee, err := simulateAndEstimateERC20(ctx, s.source, chainID, transaction)
	if err != nil {
		return ERC20TransferPreparation{}, erc20PreparationError(err)
	}
	nativeBalance, err := nativeBalance(ctx, s.source, chainID, from)
	if err != nil {
		return ERC20TransferPreparation{}, errReadCFX
	}
	if err := feeShortfall(reservedFee, nativeBalance); err != nil {
		return ERC20TransferPreparation{}, err
	}
	prepared := TransferPreparation{
		ChainID:   chainID,
		From:      from.Hex(),
		To:        to.Hex(),
		AssetKind: "erc20",
		Token:     token.Hex(),
		Requested: amount.String(),
		Amount:    amount.String(),
		BalanceCheck: TransferBalanceCheck{
			Balance:       nativeBalance.String(),
			Required:      reservedFee.String(),
			TokenBalance:  tokenBalance.String(),
			TokenRequired: amount.String(),
			Sufficient:    true,
		},
		FeeEstimate: TransferFeeEstimate{
			Gas:         gas.String(),
			GasPrice:    gasPrice.String(),
			ReservedFee: reservedFee.String(),
		},
		WalletRequest: transaction.walletRequest(),
		QueriedAt:     s.now().UTC().Format(time.RFC3339Nano),
	}
	return ERC20TransferPreparation{TransferPreparation: prepared, IsWhitelisted: isWhitelistedToken(chainID, token)}, nil
}

func (s *TransferService) GetTransactionStatus(ctx context.Context, chainID int, txHash common.Hash) (TransactionStatus, error) {
	if s == nil {
		return TransactionStatus{}, errors.New("RPC source is unavailable")
	}
	return NewTransactionService(s.source).GetTransactionStatus(ctx, chainID, txHash)
}

func (s *TransferService) estimateCFXFee(ctx context.Context, chainID int, from, to common.Address, value *big.Int) (gas, gasPrice, reservedFee *big.Int, err error) {
	transaction := evmTransaction{From: from.Hex(), To: to.Hex(), Value: quantityHex(value)}
	return estimateFee(ctx, s.source, chainID, transaction)
}

func erc20Balance(ctx context.Context, source infrarpc.Caller, chainID int, token, owner common.Address) (*big.Int, error) {
	if source == nil {
		return nil, errors.New("RPC source is unavailable")
	}
	data, err := encodeERC20BalanceOf(owner)
	if err != nil {
		return nil, errors.New("cannot encode ERC-20 balance query")
	}
	var raw string
	call := evmTransaction{From: owner.Hex(), To: token.Hex(), Data: data}
	if err := source.Call(ctx, chainID, "eth_call", &raw, call, "latest"); err != nil {
		return nil, errors.New("cannot read ERC-20 balance")
	}
	return decodeERC20Uint256(raw, "balance")
}

var erc20ABI = func() abi.ABI {
	parsed, err := abi.JSON(strings.NewReader(`[
        {"constant":true,"inputs":[{"name":"account","type":"address"}],"name":"balanceOf","outputs":[{"name":"","type":"uint256"}],"payable":false,"stateMutability":"view","type":"function"},
        {"constant":true,"inputs":[{"name":"owner","type":"address"},{"name":"spender","type":"address"}],"name":"allowance","outputs":[{"name":"","type":"uint256"}],"payable":false,"stateMutability":"view","type":"function"},
        {"constant":false,"inputs":[{"name":"recipient","type":"address"},{"name":"amount","type":"uint256"}],"name":"transfer","outputs":[{"name":"","type":"bool"}],"payable":false,"stateMutability":"nonpayable","type":"function"},
        {"constant":false,"inputs":[{"name":"spender","type":"address"},{"name":"amount","type":"uint256"}],"name":"approve","outputs":[{"name":"","type":"bool"}],"payable":false,"stateMutability":"nonpayable","type":"function"}
    ]`))
	if err != nil {
		panic(err)
	}
	return parsed
}()

func encodeERC20BalanceOf(owner common.Address) (string, error) {
	data, err := erc20ABI.Pack("balanceOf", owner)
	if err != nil {
		return "", err
	}
	return hexutil.Encode(data), nil
}

func encodeERC20Transfer(to common.Address, amount *big.Int) (string, error) {
	data, err := erc20ABI.Pack("transfer", to, amount)
	if err != nil {
		return "", err
	}
	return hexutil.Encode(data), nil
}

func encodeERC20Allowance(owner, spender common.Address) (string, error) {
	data, err := erc20ABI.Pack("allowance", owner, spender)
	if err != nil {
		return "", err
	}
	return hexutil.Encode(data), nil
}

func encodeERC20Approve(spender common.Address, amount *big.Int) (string, error) {
	data, err := erc20ABI.Pack("approve", spender, amount)
	if err != nil {
		return "", err
	}
	return hexutil.Encode(data), nil
}

func validateTransferAddresses(chainID int, from, to common.Address) error {
	if chainID != MainnetChainID && chainID != TestnetChainID {
		return errors.New("unsupported chainId")
	}
	if from == (common.Address{}) {
		return errors.New("sender address cannot be zero")
	}
	if to == (common.Address{}) {
		return errors.New("recipient address cannot be zero")
	}
	return nil
}

func quantityHex(value *big.Int) string {
	if value.Sign() == 0 {
		return "0x0"
	}
	return "0x" + value.Text(16)
}
