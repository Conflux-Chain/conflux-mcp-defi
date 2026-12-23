package service

import (
	"context"
	"errors"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

type PoSPreparation struct {
	ChainID              int                  `json:"chainId"`
	From                 string               `json:"from"`
	Pool                 string               `json:"pool"`
	Name                 string               `json:"name"`
	Action               string               `json:"action"`
	RequestedAmount      string               `json:"requestedAmount,omitempty"`
	Amount               string               `json:"amount,omitempty"`
	Limit                string               `json:"limit,omitempty"`
	RestrictedPrincipal  string               `json:"restrictedPrincipal,omitempty"`
	RestrictionReasons   []string             `json:"restrictionReasons,omitempty"`
	UnlockPeriodBlocks   string               `json:"unlockPeriodBlocks,omitempty"`
	EstimatedUnlockAt    string               `json:"estimatedUnlockAt,omitempty"`
	UnlockEstimateBasis  string               `json:"unlockEstimateBasis,omitempty"`
	UnlockedPrincipal    string               `json:"unlockedPrincipal,omitempty"`
	PoolWithdrawable     string               `json:"poolWithdrawable,omitempty"`
	ExpectedAssetChanges []AssetChange        `json:"expectedAssetChanges"`
	BalanceCheck         TransferBalanceCheck `json:"balanceCheck"`
	FeeEstimate          TransferFeeEstimate  `json:"feeEstimate"`
	WalletRequest        WalletRequest        `json:"walletRequest"`
}

func requestedVotes(action, text string, unit *big.Int) (*big.Int, error) {
	switch action {
	case "claim_rewards":
		if text != "" {
			return nil, errors.New("omit amount to claim all rewards")
		}
		return nil, nil
	case "stake", "unstake", "withdraw_principal":
		if text == "all" {
			return nil, nil
		}
	default:
		return nil, errors.New("unsupported PoS action")
	}
	text = strings.TrimLeft(text, "0")
	if len(text) == 0 || len(text) > 78 || text[0] < '1' || text[0] > '9' {
		return nil, errors.New("amount must be a positive decimal Drip string or all")
	}
	n, ok := new(big.Int).SetString(text, 10)
	if !ok || n.BitLen() > 256 {
		return nil, errors.New("amount must be a positive decimal Drip string or all")
	}
	votes, rem := new(big.Int).QuoRem(n, unit, new(big.Int))
	if rem.Sign() != 0 || !votes.IsUint64() {
		return nil, errors.New("amount must be a whole number of votes within uint64 range")
	}
	return votes, nil
}

func (s *PoSService) PreparePoSPoolTransaction(ctx context.Context, id int, from, pool common.Address, action, amount string) (PoSPreparation, error) {
	var empty PoSPreparation
	selected, err := standardPools(id, &pool)
	if err != nil {
		return empty, err
	}
	p := selected[0]
	if from == (common.Address{}) {
		return empty, errors.New("invalid from address")
	}
	votes, err := requestedVotes(action, amount, p.Unit)
	if err != nil {
		return empty, err
	}
	if s == nil || s.source == nil {
		return empty, errors.New("PoS source unavailable")
	}
	out := PoSPreparation{ChainID: id, From: from.Hex(), Pool: pool.Hex(), Name: p.Name, Action: action, RequestedAmount: amount, ExpectedAssetChanges: []AssetChange{}}
	var b rpc.Block
	switch action {
	case "stake", "claim_rewards":
		b, err = s.pools.VerifiedBlock(ctx, id, selected)
		if err != nil {
			return empty, err
		}
		if action == "stake" {
			if err = s.pools.VerifyUnits(ctx, id, b, selected); err != nil {
				return empty, err
			}
		} else {
			reward, err := s.pools.Rewards(ctx, id, b, p, from)
			if err != nil {
				return empty, err
			}
			if reward.Sign() == 0 {
				return empty, errors.New("pool has no claimable rewards")
			}
			out.expectCFX(reward)
		}
	case "unstake", "withdraw_principal":
		snap, err := s.pools.Snapshot(ctx, id, from, selected, pospool.Details)
		if err != nil {
			return empty, err
		}
		b = snap.Block
		votes, err = s.applyLimits(ctx, &out, snap, votes)
		if err != nil {
			return empty, err
		}
	}
	balance, err := nativeBalance(ctx, s.source, id, from)
	if err != nil {
		return empty, err
	}
	if balance.BitLen() > 256 {
		return empty, errors.New("invalid CFX balance")
	}
	if action == "stake" && amount == "all" {
		votes = initialStakeVotes(balance, p.Unit)
	}
	if err = s.prepareWallet(ctx, &out, p.Unit, votes, balance); err != nil {
		return empty, err
	}
	if err = s.pools.CheckBlock(ctx, id, b); err != nil {
		return empty, err
	}
	return out, nil
}

func (s *PoSService) applyLimits(ctx context.Context, out *PoSPreparation, snap pospool.Snapshot, votes *big.Int) (*big.Int, error) {
	r := snap.Rows[0]
	exit, withdraw := poolLimits(r)
	limit := withdraw
	if out.Action == "unstake" {
		limit = exit
	}
	maxVotes := new(big.Int).Quo(limit, r.Pool.Unit)
	if maxVotes.Sign() == 0 || votes != nil && votes.Cmp(maxVotes) > 0 {
		if out.Action == "unstake" {
			return nil, errors.New("amount exceeds unstake limit, check maturity and governance locks")
		}
		return nil, errors.New("amount exceeds withdrawal limit, check unlocked principal and pool funds")
	}
	if votes == nil {
		votes = maxVotes
	}
	out.Limit = limit.String()
	if out.Action == "withdraw_principal" {
		out.UnlockedPrincipal = principal(r, r.Unlocked).String()
		out.PoolWithdrawable = r.Withdrawable.String()
		return votes, nil
	}
	out.RestrictedPrincipal = new(big.Int).Sub(principal(r, r.Available), limit).String()
	if r.Matured.Cmp(r.Available) < 0 {
		out.RestrictionReasons = append(out.RestrictionReasons, "staking_period")
	}
	if r.Governance.Sign() > 0 {
		out.RestrictionReasons = append(out.RestrictionReasons, "governance_lock")
	}
	u, err := s.pools.Unlock(ctx, out.ChainID, snap.Block, r.Pool)
	if err != nil {
		return nil, err
	}
	out.UnlockPeriodBlocks = strconv.FormatUint(u.Blocks, 10)
	out.EstimatedUnlockAt = u.At.Format(time.RFC3339)
	out.UnlockEstimateBasis = "recent_block_times"
	if u.Rough {
		out.UnlockEstimateBasis = "rough_one_second_per_block"
	}
	return votes, nil
}

func initialStakeVotes(balance, unit *big.Int) *big.Int {
	if balance.Sign() <= 0 {
		return new(big.Int)
	}
	return new(big.Int).Quo(new(big.Int).Sub(balance, big.NewInt(1)), unit)
}

func (out *PoSPreparation) expectCFX(value *big.Int) {
	amount, decimals := value.String(), uint8(18)
	out.ExpectedAssetChanges = []AssetChange{{Kind: "native", Address: "native", Symbol: "CFX", Decimals: &decimals, Name: "Conflux Network Token", Amount: &amount}}
}

func (s *PoSService) prepareWallet(ctx context.Context, out *PoSPreparation, unit, votes, balance *big.Int) error {
	for {
		if votes != nil && votes.Sign() == 0 {
			return errors.New("insufficient CFX for one vote and network fee")
		}
		data, err := pospool.TransactionData(out.Action, votes)
		if err != nil {
			return err
		}
		tx := evmTransaction{From: out.From, To: out.Pool, Data: hexutil.Encode(data)}
		spend := new(big.Int)
		if votes != nil {
			amount := new(big.Int).Mul(votes, unit)
			out.Amount = amount.String()
			switch out.Action {
			case "stake":
				spend.Set(amount)
				tx.Value = quantityHex(amount)
				out.expectCFX(new(big.Int).Neg(amount))
			case "withdraw_principal":
				out.expectCFX(amount)
			}
		}
		gas, price, fee, err := estimateFee(ctx, s.source, out.ChainID, tx)
		if err != nil || gas.Sign() <= 0 || price.Sign() <= 0 || fee.BitLen() > 256 {
			return errors.New("cannot estimate positive PoS network fee")
		}
		required := new(big.Int).Add(spend, fee)
		if balance.Cmp(required) < 0 {
			// Only a successful estimate can justify trying one fewer vote.
			if out.Action == "stake" && out.RequestedAmount == "all" {
				votes.Sub(votes, big.NewInt(1))
				continue
			}
			return errors.New("insufficient wallet CFX for principal and network fee")
		}
		final, err := nativeBalance(ctx, s.source, out.ChainID, common.HexToAddress(out.From))
		if err != nil || final.BitLen() > 256 || final.Cmp(required) < 0 {
			return errors.New("cannot confirm sufficient wallet CFX for principal and network fee, retry")
		}
		out.FeeEstimate = TransferFeeEstimate{Gas: gas.String(), GasPrice: price.String(), ReservedFee: fee.String()}
		out.BalanceCheck = TransferBalanceCheck{Balance: final.String(), Required: required.String(), Sufficient: true}
		out.WalletRequest = WalletRequest{Method: "eth_sendTransaction", Params: []WalletTransaction{WalletTransaction(tx)}}
		return nil
	}
}
