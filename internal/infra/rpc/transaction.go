package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
)

type Transaction struct {
	Hash        common.Hash     `json:"hash"`
	BlockHash   *common.Hash    `json:"blockHash"`
	BlockNumber *hexutil.Uint64 `json:"blockNumber"`
	From        *common.Address `json:"from"`
	To          *common.Address `json:"to"`
	Value       *hexutil.Big    `json:"value"`
}

type Receipt struct {
	TransactionHash common.Hash       `json:"transactionHash"`
	BlockHash       common.Hash       `json:"blockHash"`
	BlockNumber     *hexutil.Uint64   `json:"blockNumber"`
	From            *common.Address   `json:"from"`
	To              *common.Address   `json:"to"`
	ContractAddress *common.Address   `json:"contractAddress"`
	Status          string            `json:"status"`
	GasFee          json.RawMessage   `json:"gasFee"`
	Logs            []json.RawMessage `json:"logs"`
}

func ReadReceipt(ctx context.Context, source Caller, chainID int, hash common.Hash) (*Receipt, error) {
	var receipt *Receipt
	if err := source.Call(ctx, chainID, "eth_getTransactionReceipt", &receipt, hash.Hex()); err != nil {
		return nil, errors.New("cannot read transaction receipt")
	}
	// eSpace system transactions can explicitly identify the zero address as sender.
	if receipt != nil && (hash == (common.Hash{}) || receipt.TransactionHash != hash || receipt.BlockHash == (common.Hash{}) ||
		receipt.From == nil || receipt.BlockNumber == nil) {
		return nil, errors.New("invalid transaction receipt")
	}
	return receipt, nil
}

func ReadTransaction(ctx context.Context, source Caller, chainID int, hash common.Hash) (*Transaction, error) {
	var tx *Transaction
	if err := source.Call(ctx, chainID, "eth_getTransactionByHash", &tx, hash.Hex()); err != nil {
		return nil, errors.New("cannot read transaction")
	}
	if tx != nil && (hash == (common.Hash{}) || tx.Hash != hash || tx.From == nil) {
		return nil, errors.New("invalid transaction")
	}
	return tx, nil
}

// Fee reads the eSpace gasFee quantity. A malformed fee does not invalidate the receipt.
func (r *Receipt) Fee() *big.Int {
	var fee *hexutil.Big
	if json.Unmarshal(r.GasFee, &fee) != nil || fee == nil {
		return nil
	}
	return fee.ToInt()
}

var transferEvent = crypto.Keccak256Hash([]byte("Transfer(address,address,uint256)"))

type TokenTransfer struct {
	Token, From, To common.Address
	Amount          *big.Int // nil if the log index is malformed or repeated
	logIndex        *hexutil.Uint64
}

// TokenTransfers decodes only standard ERC-20 logs. ERC-721 indexes the third argument.
func (r *Receipt) TokenTransfers() []TokenTransfer {
	var transfers []TokenTransfer
	indexCounts := make(map[hexutil.Uint64]int)
	for _, raw := range r.Logs {
		var log struct {
			Address                    common.Address
			Topics                     []common.Hash
			Data                       hexutil.Bytes
			LogIndex                   json.RawMessage
			Removed                    bool
			TransactionHash, BlockHash *common.Hash
		}
		if json.Unmarshal(raw, &log) != nil || log.Removed || log.Address == (common.Address{}) ||
			(log.TransactionHash != nil && *log.TransactionHash != r.TransactionHash) ||
			(log.BlockHash != nil && *log.BlockHash != r.BlockHash) {
			continue
		}
		// A log index identifies one event, even across different contracts and event types.
		var index *hexutil.Uint64
		validIndex := len(log.LogIndex) == 0 || json.Unmarshal(log.LogIndex, &index) == nil
		if validIndex && index != nil {
			indexCounts[*index]++
		}
		if len(log.Topics) != 3 || log.Topics[0] != transferEvent || len(log.Data) != 32 {
			continue
		}
		from, to := common.BytesToAddress(log.Topics[1][:]), common.BytesToAddress(log.Topics[2][:])
		if common.BytesToHash(from[:]) != log.Topics[1] || common.BytesToHash(to[:]) != log.Topics[2] {
			continue
		}
		transfer := TokenTransfer{Token: log.Address, From: from, To: to, logIndex: index}
		if validIndex {
			transfer.Amount = new(big.Int).SetBytes(log.Data)
		}
		transfers = append(transfers, transfer)
	}
	for i, transfer := range transfers {
		if transfer.logIndex != nil && indexCounts[*transfer.logIndex] > 1 {
			transfers[i].Amount = nil
		}
	}
	return transfers
}

type Trace struct {
	TransactionHash common.Hash `json:"transactionHash"`
	BlockHash       common.Hash `json:"blockHash"`
	BlockNumber     *uint64     `json:"blockNumber"`
	Path            []int       `json:"traceAddress"`
	Subtraces       *int        `json:"subtraces"`
	Valid           *bool       `json:"valid"`
	Error           string      `json:"error"`
	Type            string      `json:"type"`
	Action          struct {
		CallType               string
		From, To               *common.Address
		Value                  *hexutil.Big
		Address, RefundAddress *common.Address
		Balance                *hexutil.Big
	} `json:"action"`
	Result *struct {
		Address *common.Address
	} `json:"result"`
}

func (t *Trace) Reverted() bool {
	return t.Error != "" || (t.Valid != nil && !*t.Valid)
}

func ReadTraces(ctx context.Context, source Caller, chainID int, receipt *Receipt) ([]Trace, error) {
	var traces []Trace
	if err := source.Call(ctx, chainID, "trace_transaction", &traces, receipt.TransactionHash.Hex()); err != nil {
		return nil, errors.New("cannot read transaction traces")
	}
	for i := range traces {
		t := &traces[i]
		if t.TransactionHash != receipt.TransactionHash || t.BlockHash != receipt.BlockHash ||
			(t.BlockNumber != nil && *t.BlockNumber != uint64(*receipt.BlockNumber)) ||
			t.Path == nil || t.Subtraces == nil || *t.Subtraces < 0 {
			return nil, errors.New("invalid transaction trace")
		}
	}
	slices.SortFunc(traces, func(a, b Trace) int { return slices.Compare(a.Path, b.Path) })
	if len(traces) == 0 || len(traces[0].Path) != 0 || !completeTree(traces) {
		return nil, errors.New("incomplete transaction traces")
	}
	return traces, nil
}

// eSpace subtraces counts all descendants, not just immediate children.
// In path order each complete subtree occupies one contiguous range.
func completeTree(traces []Trace) bool {
	root := &traces[0]
	if *root.Subtraces != len(traces)-1 {
		return false
	}
	for i, child := 1, 0; i < len(traces); child++ {
		t := &traces[i]
		depth := len(root.Path)
		if len(t.Path) != depth+1 || !slices.Equal(t.Path[:depth], root.Path) || t.Path[depth] != child ||
			*t.Subtraces >= len(traces)-i {
			return false
		}
		end := i + 1 + *t.Subtraces
		if !completeTree(traces[i:end]) {
			return false
		}
		i = end
	}
	return true
}
