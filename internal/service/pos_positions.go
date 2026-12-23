package service

import (
	"context"
	"errors"
	"math/big"
	"strconv"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

type Positions struct {
	ChainID     int            `json:"chainId"`
	Address     string         `json:"address"`
	BlockNumber string         `json:"blockNumber"`
	BlockHash   string         `json:"blockHash"`
	Positions   []PoolPosition `json:"positions"`
}

type PoolPosition struct {
	Pool             string        `json:"pool"`
	Name             string        `json:"name"`
	Principal        PoolPrincipal `json:"principal"`
	ClaimableRewards string        `json:"claimableRewards"`
	Limits           PoolLimits    `json:"limits"`
}

type PoolPrincipal struct {
	Staked    string `json:"staked"`
	Unstaking string `json:"unstaking"`
	Unlocked  string `json:"unlocked"`
}

type PoolLimits struct {
	Unstake           string `json:"unstake"`
	WithdrawPrincipal string `json:"withdrawPrincipal"`
}

type PoSBalances struct {
	Block                      rpc.Block
	Wallet, Principal, Rewards *big.Int
}

func standardPools(id int, selected *common.Address) ([]pospool.Pool, error) {
	list, err := pospool.Pools(id)
	if err != nil {
		return nil, err
	}
	var out []pospool.Pool
	for _, p := range list {
		if selected != nil && p.Address != *selected {
			continue
		}
		if p.Type == pospool.Standard {
			out = append(out, p)
		} else if selected != nil {
			return nil, errors.New("liquid staking pool supports listing only")
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	if selected != nil {
		other := MainnetChainID
		if id == MainnetChainID {
			other = TestnetChainID
		}
		elsewhere, _ := pospool.Pools(other)
		for _, p := range elsewhere {
			if p.Address == *selected {
				return nil, errors.New("pool is on another network, check chainId")
			}
		}
	}
	return nil, errors.New("pool is not in the allowlist for this network")
}

func (s *PoSService) GetPoSPoolPositions(ctx context.Context, id int, account common.Address, pool *common.Address) (Positions, error) {
	pools, err := standardPools(id, pool)
	if err != nil {
		return Positions{}, err
	}
	snap, err := s.pools.Snapshot(ctx, id, account, pools, pospool.Details)
	if err != nil {
		return Positions{}, err
	}
	out := Positions{ChainID: id, Address: account.Hex(), BlockNumber: strconv.FormatUint(snap.Block.Number, 10), BlockHash: snap.Block.Hash.Hex()}
	for _, r := range snap.Rows {
		exit, withdraw := poolLimits(r)
		pending := new(big.Int).Sub(r.Votes, r.Available)
		pending.Sub(pending, r.Unlocked)
		out.Positions = append(out.Positions, PoolPosition{
			Pool: r.Pool.Address.Hex(), Name: r.Pool.Name,
			Principal: PoolPrincipal{
				Staked:    principal(r, r.Available).String(),
				Unstaking: principal(r, pending).String(),
				Unlocked:  principal(r, r.Unlocked).String(),
			},
			ClaimableRewards: r.Rewards.String(),
			Limits:           PoolLimits{Unstake: exit.String(), WithdrawPrincipal: withdraw.String()},
		})
	}
	return out, nil
}

func principal(r pospool.Row, votes *big.Int) *big.Int { return new(big.Int).Mul(votes, r.Pool.Unit) }

func unstakeVotes(available, matured, reserved *big.Int) *big.Int {
	if reserved.Cmp(available) >= 0 {
		return new(big.Int)
	}
	free := new(big.Int).Sub(available, reserved)
	if free.Cmp(matured) > 0 {
		return free.Set(matured)
	}
	return free
}

func poolLimits(r pospool.Row) (*big.Int, *big.Int) {
	// Unmatured principal can cover the governance lock. Never subtract it twice.
	reserved, rem := new(big.Int).QuoRem(r.Governance, r.Pool.Unit, new(big.Int))
	if rem.Sign() > 0 {
		reserved.Add(reserved, big.NewInt(1))
	}
	free := unstakeVotes(r.Available, r.Matured, reserved)
	paid := new(big.Int).Quo(r.Withdrawable, r.Pool.Unit)
	if paid.Cmp(r.Unlocked) > 0 {
		paid.Set(r.Unlocked)
	}
	return principal(r, free), principal(r, paid)
}

func (s *PoSService) OverviewBalances(ctx context.Context, id int, account common.Address) (PoSBalances, error) {
	pools, err := standardPools(id, nil)
	if err != nil {
		return PoSBalances{}, err
	}
	snap, err := s.pools.Snapshot(ctx, id, account, pools, pospool.Overview)
	if err != nil {
		return PoSBalances{}, err
	}
	out := PoSBalances{Block: snap.Block, Wallet: snap.Wallet, Principal: new(big.Int), Rewards: new(big.Int)}
	for _, r := range snap.Rows {
		out.Principal.Add(out.Principal, principal(r, r.Votes))
		out.Rewards.Add(out.Rewards, r.Rewards)
	}
	return out, nil
}
