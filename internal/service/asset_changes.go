package service

import (
	"context"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

type AssetChange struct {
	Kind     string  `json:"kind"`
	Address  string  `json:"address"`
	Amount   *string `json:"amount"`
	Reason   string  `json:"reason,omitempty"`
	Symbol   string  `json:"symbol,omitempty"`
	Decimals *uint8  `json:"decimals,omitempty"`
	Name     string  `json:"name,omitempty"`
}

func (s *TransactionService) assetChanges(ctx context.Context, chainID int, receipt *infrarpc.Receipt) []AssetChange {
	changes := []AssetChange{}
	native, reason := s.nativeNet(ctx, chainID, receipt)
	if native == nil || native.Sign() != 0 {
		decimals := uint8(18)
		change := AssetChange{
			Kind: "native", Address: "native", Symbol: "CFX", Decimals: &decimals,
			Name: "Conflux Network Token", Reason: reason,
		}
		if native != nil {
			amount := native.String()
			change.Amount = &amount
		}
		changes = append(changes, change)
	}

	// Zero denotes minting or burning in ERC-20 Transfer events.
	if *receipt.From == (common.Address{}) {
		return changes
	}
	nets := make(map[common.Address]*big.Int)
	for _, transfer := range receipt.TokenTransfers() {
		if transfer.From != *receipt.From && transfer.To != *receipt.From {
			continue
		}
		if transfer.Amount == nil {
			// An ambiguous event invalidates the whole token total, including a net zero.
			nets[transfer.Token] = nil
			continue
		}
		net, seen := nets[transfer.Token]
		if !seen {
			net = new(big.Int)
			nets[transfer.Token] = net
		}
		if net != nil {
			addTransfer(net, *receipt.From, transfer.From, transfer.To, transfer.Amount)
		}
	}
	firstToken := len(changes)
	tokens, _ := ListWhitelistedTokens(chainID)
	for contract, net := range nets {
		if net != nil && net.Sign() == 0 {
			continue
		}
		change := AssetChange{Kind: "ERC20", Address: contract.Hex()}
		if net == nil {
			change.Reason = "invalid_log_index"
		} else {
			amount := net.String()
			change.Amount = &amount
		}
		for _, token := range tokens {
			if strings.EqualFold(token.Address, change.Address) {
				change.Name, change.Symbol, change.Decimals = token.Name, token.Symbol, &token.Decimals
				break
			}
		}
		changes = append(changes, change)
	}
	slices.SortFunc(changes[firstToken:], func(a, b AssetChange) int {
		return strings.Compare(a.Address, b.Address)
	})
	return changes
}

func addTransfer(net *big.Int, account, from, to common.Address, value *big.Int) {
	if account == from {
		net.Sub(net, value)
	}
	if account == to {
		net.Add(net, value)
	}
}

func (s *TransactionService) nativeNet(ctx context.Context, chainID int, receipt *infrarpc.Receipt) (*big.Int, string) {
	// Bound both optional reads so a slow node cannot hold the receipt indefinitely.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	account := *receipt.From
	tx, err := infrarpc.ReadTransaction(ctx, s.source, chainID, receipt.TransactionHash)
	if err != nil || tx == nil || tx.Value == nil || *tx.From != account ||
		tx.BlockHash == nil || *tx.BlockHash != receipt.BlockHash ||
		(tx.BlockNumber != nil && *tx.BlockNumber != *receipt.BlockNumber) {
		return nil, "transaction_unverified"
	}
	traces, err := infrarpc.ReadTraces(ctx, s.source, chainID, receipt)
	if err != nil {
		return nil, "trace_unavailable"
	}
	root := &traces[0]
	if root.Reverted() || root.Action.From == nil || *root.Action.From != account ||
		root.Action.Value == nil || root.Action.Value.ToInt().Cmp(tx.Value.ToInt()) != 0 {
		return nil, "trace_mismatch"
	}
	target := tx.To
	if target == nil {
		target = receipt.ContractAddress
		if target == nil || receipt.To != nil || root.Type != "create" ||
			root.Result == nil || root.Result.Address == nil || *root.Result.Address != *target {
			return nil, "trace_mismatch"
		}
	} else if root.Type != "call" || root.Action.CallType != "call" || root.Action.To == nil ||
		*root.Action.To != *target || (receipt.To != nil && *receipt.To != *target) || receipt.ContractAddress != nil {
		return nil, "trace_mismatch"
	}

	net := new(big.Int)
	addTransfer(net, account, *tx.From, *target, tx.Value.ToInt())
	// ReadTraces verifies contiguous subtrees, so the parent is always one level up.
	stack := []executionContext{{address: *target}}
	for i := 1; i < len(traces); i++ {
		trace := &traces[i]
		if trace.Reverted() {
			// No value transfer survives a revert, including successful descendants.
			i += *trace.Subtraces
			continue
		}
		depth := len(trace.Path)
		child, ok := addInternalTransfer(net, account, stack[depth-1], trace)
		if !ok {
			return nil, "trace_mismatch"
		}
		stack = append(stack[:depth], child)
	}
	return net, ""
}

type executionContext struct {
	address  common.Address
	readOnly bool
}

func addInternalTransfer(net *big.Int, account common.Address, parent executionContext, trace *infrarpc.Trace) (executionContext, bool) {
	action := trace.Action
	from, to, value := action.From, action.To, action.Value
	if trace.Type == "suicide" || trace.Type == "selfdestruct" {
		from, to, value = action.Address, action.RefundAddress, action.Balance
	}
	if from == nil || *from != parent.address {
		return executionContext{}, false
	}
	switch trace.Type {
	case "call":
		if to == nil || (trace.Valid == nil && trace.Result == nil) {
			return executionContext{}, false
		}
		switch action.CallType {
		case "delegatecall", "callcode":
			// Only the code changes. Descendants still spend from the caller.
			return parent, true
		case "staticcall":
			return executionContext{address: *to, readOnly: true}, true
		case "call":
		default:
			return executionContext{}, false
		}
	case "create":
		if parent.readOnly || trace.Result == nil {
			return executionContext{}, false
		}
		to = trace.Result.Address
	case "suicide", "selfdestruct":
		if parent.readOnly || *trace.Subtraces != 0 {
			return executionContext{}, false
		}
	default:
		return executionContext{}, false
	}
	if to == nil || value == nil || (parent.readOnly && value.ToInt().Sign() != 0) {
		return executionContext{}, false
	}
	addTransfer(net, account, *from, *to, value.ToInt())
	return executionContext{address: *to, readOnly: parent.readOnly}, true
}
