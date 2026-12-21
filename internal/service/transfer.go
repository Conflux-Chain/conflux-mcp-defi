package service

import (
	"context"
	"errors"
	"math/big"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"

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
	Balance    string `json:"balance"`
	Required   string `json:"required"`
	Sufficient bool   `json:"sufficient"`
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

func (s *TransferService) nativeBalance(ctx context.Context, chainID int, from common.Address) (*big.Int, error) {
	var raw string
	if err := s.source.Call(ctx, chainID, "eth_getBalance", &raw, from.Hex(), "latest"); err != nil {
		return nil, errors.New("cannot read CFX balance")
	}
	return parseQuantity(raw, "CFX balance")
}

func (s *TransferService) estimateCFXFee(ctx context.Context, chainID int, from, to common.Address, value *big.Int) (gas, gasPrice, reservedFee *big.Int, err error) {
	var gasRaw string
	transaction := evmTransaction{From: from.Hex(), To: to.Hex(), Value: quantityHex(value)}
	if err = s.source.Call(ctx, chainID, "eth_estimateGas", &gasRaw, transaction); err != nil {
		return nil, nil, nil, errors.New("cannot estimate CFX gas")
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
