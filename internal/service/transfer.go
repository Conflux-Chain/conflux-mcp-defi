package service

import (
	"context"
	"errors"
	"math/big"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

const transferFeeSafetyNumerator = 120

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

type evmTransaction struct {
	From  string `json:"from"`
	To    string `json:"to"`
	Value string `json:"value,omitempty"`
	Data  string `json:"data,omitempty"`
}

func NewTransferService(source infrarpc.Caller) *TransferService {
	return &TransferService{source: source, now: time.Now}
}

func (s *TransferService) PrepareCFXTransfer(ctx context.Context, chainID int, from, to common.Address, value *big.Int) (TransferPreparation, error) {
	if err := validateTransferAddresses(chainID, from, to); err != nil {
		return TransferPreparation{}, err
	}
	if value == nil || value.Sign() < 0 {
		return TransferPreparation{}, errors.New("amount must be a non-negative integer")
	}
	if s == nil || s.source == nil {
		return TransferPreparation{}, errors.New("RPC source is unavailable")
	}
	balance, err := s.nativeBalance(ctx, chainID, from)
	if err != nil {
		return TransferPreparation{}, err
	}
	gas, gasPrice, reservedFee, err := s.estimateCFXFee(ctx, chainID, from, to, value)
	if err != nil {
		return TransferPreparation{}, err
	}
	required := new(big.Int).Add(new(big.Int).Set(value), reservedFee)
	if balance.Cmp(required) < 0 {
		return TransferPreparation{}, errors.New("insufficient CFX balance")
	}
	return TransferPreparation{
		ChainID:   chainID,
		From:      from.Hex(),
		To:        to.Hex(),
		AssetKind: "cfx",
		Requested: value.String(),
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
	balance, err := s.nativeBalance(ctx, chainID, from)
	if err != nil {
		return TransferPreparation{}, err
	}
	zero := big.NewInt(0)
	_, _, reservedFee, err := s.estimateCFXFee(ctx, chainID, from, to, zero)
	if err != nil {
		return TransferPreparation{}, err
	}
	if balance.Cmp(reservedFee) <= 0 {
		return TransferPreparation{}, errors.New("insufficient CFX balance for transfer fee")
	}
	candidate := new(big.Int).Sub(balance, reservedFee)
	for i := 0; i < 3; i++ {
		_, _, nextFee, estimateErr := s.estimateCFXFee(ctx, chainID, from, to, candidate)
		if estimateErr != nil {
			return TransferPreparation{}, estimateErr
		}
		if balance.Cmp(nextFee) <= 0 {
			return TransferPreparation{}, errors.New("insufficient CFX balance for transfer fee")
		}
		next := new(big.Int).Sub(balance, nextFee)
		if next.Cmp(candidate) == 0 {
			candidate = next
			break
		}
		candidate = next
	}
	preparation, err := s.PrepareCFXTransfer(ctx, chainID, from, to, candidate)
	if err != nil {
		return TransferPreparation{}, err
	}
	preparation.Requested = "all"
	return preparation, nil
}

func (s *TransferService) PrepareERC20Transfer(ctx context.Context, chainID int, from, to, token common.Address, amount *big.Int) (TransferPreparation, error) {
	if err := validateTransferAddresses(chainID, from, to); err != nil {
		return TransferPreparation{}, err
	}
	if token == (common.Address{}) {
		return TransferPreparation{}, errors.New("token address cannot be zero")
	}
	if amount == nil || amount.Sign() < 0 {
		return TransferPreparation{}, errors.New("amount must be a non-negative integer")
	}
	if s == nil || s.source == nil {
		return TransferPreparation{}, errors.New("RPC source is unavailable")
	}
	var code string
	if err := s.source.Call(ctx, chainID, "eth_getCode", &code, token.Hex(), "latest"); err != nil {
		return TransferPreparation{}, errors.New("cannot read token contract")
	}
	if strings.TrimPrefix(code, "0x") == "" {
		return TransferPreparation{}, errors.New("token contract does not exist")
	}
	tokenBalance, err := s.erc20Balance(ctx, chainID, token, from)
	if err != nil {
		return TransferPreparation{}, err
	}
	if tokenBalance.Cmp(amount) < 0 {
		return TransferPreparation{}, errors.New("insufficient ERC-20 balance")
	}
	data, err := encodeERC20Transfer(to, amount)
	if err != nil {
		return TransferPreparation{}, errors.New("cannot encode ERC-20 transfer")
	}
	transaction := evmTransaction{From: from.Hex(), To: token.Hex(), Data: data}
	gas, gasPrice, reservedFee, err := s.estimateFee(ctx, chainID, transaction)
	if err != nil {
		return TransferPreparation{}, errors.New("cannot estimate ERC-20 gas")
	}
	nativeBalance, err := s.nativeBalance(ctx, chainID, from)
	if err != nil {
		return TransferPreparation{}, err
	}
	if nativeBalance.Cmp(reservedFee) < 0 {
		return TransferPreparation{}, errors.New("insufficient CFX balance for network fee")
	}
	return TransferPreparation{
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
		WalletRequest: WalletRequest{
			Method: "eth_sendTransaction",
			Params: []WalletTransaction{{
				From: from.Hex(),
				To:   token.Hex(),
				Data: data,
			}},
		},
		QueriedAt: s.now().UTC().Format(time.RFC3339Nano),
	}, nil
}

func (s *TransferService) nativeBalance(ctx context.Context, chainID int, from common.Address) (*big.Int, error) {
	var raw string
	if err := s.source.Call(ctx, chainID, "eth_getBalance", &raw, from.Hex(), "latest"); err != nil {
		return nil, errors.New("cannot read CFX balance")
	}
	return parseQuantity(raw, "CFX balance")
}

func (s *TransferService) estimateCFXFee(ctx context.Context, chainID int, from, to common.Address, value *big.Int) (gas, gasPrice, reservedFee *big.Int, err error) {
	transaction := evmTransaction{From: from.Hex(), To: to.Hex(), Value: quantityHex(value)}
	return s.estimateFee(ctx, chainID, transaction)
}

func (s *TransferService) estimateFee(ctx context.Context, chainID int, transaction evmTransaction) (gas, gasPrice, reservedFee *big.Int, err error) {
	var gasRaw string
	if err = s.source.Call(ctx, chainID, "eth_estimateGas", &gasRaw, transaction); err != nil {
		return nil, nil, nil, errors.New("cannot estimate gas")
	}
	gas, err = parseQuantity(gasRaw, "gas estimate")
	if err != nil {
		return nil, nil, nil, err
	}
	var gasPriceRaw string
	if err = s.source.Call(ctx, chainID, "eth_gasPrice", &gasPriceRaw); err != nil {
		return nil, nil, nil, errors.New("cannot read gas price")
	}
	gasPrice, err = parseQuantity(gasPriceRaw, "gas price")
	if err != nil {
		return nil, nil, nil, err
	}
	rawFee := new(big.Int).Mul(gas, gasPrice)
	reservedFee = new(big.Int).Mul(rawFee, big.NewInt(transferFeeSafetyNumerator))
	reservedFee.Add(reservedFee, big.NewInt(99))
	reservedFee.Quo(reservedFee, big.NewInt(100))
	return gas, gasPrice, reservedFee, nil
}

func (s *TransferService) erc20Balance(ctx context.Context, chainID int, token, owner common.Address) (*big.Int, error) {
	data, err := encodeERC20BalanceOf(owner)
	if err != nil {
		return nil, errors.New("cannot encode ERC-20 balance query")
	}
	var raw string
	call := evmTransaction{From: owner.Hex(), To: token.Hex(), Data: data}
	if err := s.source.Call(ctx, chainID, "eth_call", &raw, call, "latest"); err != nil {
		return nil, errors.New("cannot read ERC-20 balance")
	}
	return parseQuantity(raw, "ERC-20 balance")
}

var erc20ABI = func() abi.ABI {
	parsed, err := abi.JSON(strings.NewReader(`[
        {"constant":true,"inputs":[{"name":"account","type":"address"}],"name":"balanceOf","outputs":[{"name":"","type":"uint256"}],"payable":false,"stateMutability":"view","type":"function"},
        {"constant":false,"inputs":[{"name":"recipient","type":"address"},{"name":"amount","type":"uint256"}],"name":"transfer","outputs":[{"name":"","type":"bool"}],"payable":false,"stateMutability":"nonpayable","type":"function"}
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

func parseQuantity(raw, name string) (*big.Int, error) {
	if !strings.HasPrefix(raw, "0x") || len(raw) == 2 {
		return nil, errors.New(name + " is invalid")
	}
	value, ok := new(big.Int).SetString(raw[2:], 16)
	if !ok || value.Sign() < 0 {
		return nil, errors.New(name + " is invalid")
	}
	return value, nil
}

func quantityHex(value *big.Int) string {
	if value.Sign() == 0 {
		return "0x0"
	}
	return "0x" + value.Text(16)
}
