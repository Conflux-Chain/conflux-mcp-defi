package service

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

type TransactionService struct {
	source infrarpc.Caller
}

func NewTransactionService(source infrarpc.Caller) *TransactionService {
	return &TransactionService{source: source}
}

type TransactionStatus struct {
	ChainID                   int           `json:"chainId"`
	Hash                      string        `json:"txHash"`
	Status                    string        `json:"status"`
	From                      string        `json:"from,omitempty"`
	NetworkFee                *string       `json:"networkFee,omitempty"`
	AssetChanges              []AssetChange `json:"assetChanges,omitzero"`
	ERC20ChangesUnknownReason string        `json:"erc20ChangesUnknownReason,omitempty"`
	BlockNumber               string        `json:"blockNumber,omitempty"`
	Confirmations             uint64        `json:"confirmations"`
	SafeStatus                string        `json:"safeStatus"`
	FinalizedStatus           string        `json:"finalizedStatus"`
	ResubmissionRecommended   bool          `json:"resubmissionRecommended"`
	QueriedAt                 string        `json:"queriedAt"`
}

// An unknown fee must be explicit on mined transactions and absent before mining.
func (s TransactionStatus) MarshalJSON() ([]byte, error) {
	type status TransactionStatus
	if s.Status == "executed" || s.Status == "failed" {
		return json.Marshal(struct {
			status
			NetworkFee *string `json:"networkFee"`
		}{status(s), s.NetworkFee})
	}
	return json.Marshal(status(s))
}

type blockLookup struct {
	Number string `json:"number"`
}

func (s *TransactionService) GetTransactionStatus(ctx context.Context, chainID int, hash common.Hash) (TransactionStatus, error) {
	if chainID != MainnetChainID && chainID != TestnetChainID {
		return TransactionStatus{}, errors.New("unsupported chainId")
	}
	if s == nil || s.source == nil {
		return TransactionStatus{}, errors.New("RPC source is unavailable")
	}
	base := TransactionStatus{
		ChainID:         chainID,
		Hash:            hash.Hex(),
		SafeStatus:      "not_applicable",
		FinalizedStatus: "not_applicable",
		QueriedAt:       time.Now().UTC().Format(time.RFC3339Nano),
	}
	receipt, err := infrarpc.ReadReceipt(ctx, s.source, chainID, hash)
	if err != nil {
		return TransactionStatus{}, err
	}
	if receipt == nil {
		transaction, err := infrarpc.ReadTransaction(ctx, s.source, chainID, hash)
		if err != nil {
			return TransactionStatus{}, err
		}
		if transaction == nil {
			base.Status = "not_found"
			base.ResubmissionRecommended = true
			return base, nil
		}
		base.Status = "pending"
		base.From = transaction.From.Hex()
		return base, nil
	}
	base.From = receipt.From.Hex()
	if fee := receipt.Fee(); fee != nil {
		amount := fee.String()
		base.NetworkFee = &amount
	}
	blockNumber := new(big.Int).SetUint64(uint64(*receipt.BlockNumber))
	switch receipt.Status {
	case "0x1":
		base.Status = "executed"
	case "0x0":
		base.Status = "failed"
	default:
		return TransactionStatus{}, errors.New("transaction receipt status is invalid")
	}
	var latestRaw string
	if err := s.source.Call(ctx, chainID, "eth_blockNumber", &latestRaw); err != nil {
		return TransactionStatus{}, errors.New("cannot read latest block")
	}
	latest, err := parseQuantity(latestRaw, "latest block number")
	if err != nil {
		return TransactionStatus{}, err
	}
	base.BlockNumber = blockNumber.String()
	if latest.Cmp(blockNumber) >= 0 {
		confirmations := new(big.Int).Add(new(big.Int).Sub(latest, blockNumber), big.NewInt(1))
		if !confirmations.IsUint64() {
			return TransactionStatus{}, errors.New("confirmation count is too large")
		}
		base.Confirmations = confirmations.Uint64()
	}
	base.SafeStatus = s.blockSafetyStatus(ctx, chainID, blockNumber, "safe")
	base.FinalizedStatus = s.blockSafetyStatus(ctx, chainID, blockNumber, "finalized")
	if base.Status == "executed" {
		base.AssetChanges = s.assetChanges(ctx, chainID, receipt)
		if receipt.Logs == nil {
			base.ERC20ChangesUnknownReason = "logs_unavailable"
		}
	} else {
		base.AssetChanges = []AssetChange{}
	}
	return base, nil
}

func (s *TransactionService) blockSafetyStatus(ctx context.Context, chainID int, transactionBlock *big.Int, tag string) string {
	var block *blockLookup
	if err := s.source.Call(ctx, chainID, "eth_getBlockByNumber", &block, tag, false); err != nil || block == nil {
		return "unavailable"
	}
	blockNumber, err := parseQuantity(block.Number, tag+" block number")
	if err != nil {
		return "unavailable"
	}
	if transactionBlock.Cmp(blockNumber) <= 0 {
		if tag == "finalized" {
			return "finalized"
		}
		return "safe"
	}
	if tag == "finalized" {
		return "not_finalized"
	}
	return "not_safe"
}
