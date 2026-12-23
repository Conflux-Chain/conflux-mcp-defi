package pospool

import (
	"context"
	"errors"
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

type ReadMode uint8

const (
	Details ReadMode = iota
	Overview
)

type Row struct {
	Pool                                Pool
	Votes, Available, Matured, Unlocked *big.Int
	Rewards, Governance, Withdrawable   *big.Int
}

type Snapshot struct {
	Block  rpc.Block
	Rows   []Row
	Wallet *big.Int
}

func (c *Client) Snapshot(ctx context.Context, id int, account common.Address, pools []Pool, mode ReadMode) (Snapshot, error) {
	if c == nil || c.source == nil || len(pools) == 0 {
		return Snapshot{}, errors.New("PoS position source unavailable")
	}
	b, err := c.VerifiedBlock(ctx, id, pools)
	if err != nil {
		return Snapshot{}, err
	}
	var calls []rpc.Call3
	add := func(target common.Address, sig string, args ...[]byte) {
		calls = append(calls, rpc.Call3{Target: target, CallData: callData(sig, args...)})
	}
	for _, p := range pools {
		add(p.Address, "userSummary(address)", account.Bytes())
		add(p.Address, "userInterest(address)", account.Bytes())
		if mode == Details {
			add(p.Address, "userLockInfo(address)", account.Bytes())
			add(p.Address, "withdrawableCfx()")
		}
	}
	if mode == Overview {
		add(multicall, "getEthBalance(address)", account.Bytes())
	}
	results, err := rpc.Aggregate3(ctx, c.source, id, b.Hash, multicall, calls)
	if err != nil {
		return Snapshot{}, errors.New("cannot read all required PoS positions")
	}
	s := Snapshot{Block: b}
	var units []Pool
	for _, p := range pools {
		row, err := decodeRow(p, results, mode)
		if err != nil {
			return Snapshot{}, err
		}
		if row.Votes.Sign() > 0 {
			units = append(units, p)
		}
		s.Rows = append(s.Rows, row)
		results = results[2:]
		if mode == Details {
			results = results[2:]
		}
	}
	if mode == Overview {
		if !validResult(results[0], 1) {
			return Snapshot{}, errors.New("invalid wallet CFX balance")
		}
		s.Wallet = new(big.Int).SetBytes(results[0].ReturnData)
	}
	if err := c.VerifyUnits(ctx, id, b, units); err != nil {
		return Snapshot{}, err
	}
	if err := c.CheckBlock(ctx, id, b); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}

func (c *Client) CheckBlock(ctx context.Context, id int, b rpc.Block) error {
	head, err := rpc.BlockAt(ctx, c.source, id, b.Number)
	if err != nil || head.Hash != b.Hash {
		return errors.New("cannot confirm PoS snapshot on canonical chain, retry")
	}
	return nil
}

func validResult(r rpc.Result3, words int) bool { return r.Success && len(r.ReturnData) == 32*words }

func decodeRow(p Pool, results []rpc.Result3, mode ReadMode) (Row, error) {
	if !validResult(results[0], 6) || !validResult(results[1], 1) {
		return Row{}, errors.New("invalid PoS principal or rewards")
	}
	word := func(i int) *big.Int { return new(big.Int).SetBytes(results[0].ReturnData[32*i : 32*(i+1)]) }
	r := Row{Pool: p, Votes: word(0), Available: word(1), Matured: word(2), Unlocked: word(3), Rewards: new(big.Int).SetBytes(results[1].ReturnData)}
	// userInterest starts from currentInterest and only adds accrued rewards.
	if r.Rewards.Cmp(word(5)) < 0 {
		return Row{}, errors.New("inconsistent PoS rewards")
	}
	if r.Matured.Cmp(r.Available) > 0 || new(big.Int).Add(r.Available, r.Unlocked).Cmp(r.Votes) > 0 || new(big.Int).Mul(r.Votes, p.Unit).BitLen() > 256 {
		return Row{}, errors.New("inconsistent PoS principal")
	}
	if mode == Details {
		if !validResult(results[2], 2) || !validResult(results[3], 1) {
			return Row{}, errors.New("invalid governance or withdrawal data")
		}
		r.Governance = new(big.Int).SetBytes(results[2].ReturnData[:32])
		r.Withdrawable = new(big.Int).SetBytes(results[3].ReturnData)
	}
	return r, nil
}
