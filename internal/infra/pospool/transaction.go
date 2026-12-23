package pospool

import (
	"context"
	"errors"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

// TransactionData only accepts the four methods supported by ordinary pools.
func TransactionData(action string, votes *big.Int) ([]byte, error) {
	if action == "claim_rewards" && votes == nil {
		return callData("claimAllInterest()"), nil
	}
	if votes == nil || !votes.IsUint64() || votes.Sign() == 0 {
		return nil, errors.New("amount must represent a positive uint64 vote count")
	}
	switch action {
	case "stake":
		return voteData("increaseStake(uint64)", votes.Uint64()), nil
	case "unstake":
		return voteData("decreaseStake(uint64)", votes.Uint64()), nil
	case "withdraw_principal":
		return voteData("withdrawStake(uint64)", votes.Uint64()), nil
	default:
		return nil, errors.New("invalid PoS action or amount")
	}
}

func (c *Client) VerifiedBlock(ctx context.Context, id int, pools []Pool) (rpc.Block, error) {
	if c == nil || c.source == nil {
		return rpc.Block{}, errors.New("PoS source unavailable")
	}
	b, err := rpc.LatestBlock(ctx, c.source, id)
	if err != nil {
		return rpc.Block{}, err
	}
	return b, c.Verify(ctx, id, b, pools)
}

func (c *Client) Rewards(ctx context.Context, id int, b rpc.Block, p Pool, account common.Address) (*big.Int, error) {
	raw, err := rpc.CallAt(ctx, c.source, id, b.Hash, p.Address, callData("userInterest(address)", account.Bytes()))
	if err != nil || len(raw) != 32 {
		return nil, errors.New("cannot verify claimable rewards")
	}
	return new(big.Int).SetBytes(raw), nil
}

type UnlockEstimate struct {
	Blocks uint64
	At     time.Time
	Rough  bool
}

func (c *Client) Unlock(ctx context.Context, id int, b rpc.Block, p Pool) (UnlockEstimate, error) {
	data, err := rpc.CallAt(ctx, c.source, id, b.Hash, p.Address, callData("_poolUnlockPeriod()"))
	period := new(big.Int).SetBytes(data)
	if err != nil || len(data) != 32 || !period.IsUint64() || period.Sign() == 0 {
		return UnlockEstimate{}, errors.New("cannot verify pool unlock period")
	}
	n := period.Uint64()
	// If historical data is missing, the reference UI assumes one second per block.
	wait, rough := n, true
	if b.Number >= n {
		prev, err := rpc.BlockAt(ctx, c.source, id, b.Number-n)
		if err == nil && prev.Timestamp > 0 && prev.Timestamp < b.Timestamp {
			wait, rough = b.Timestamp-prev.Timestamp, false
		}
	}
	if ctx.Err() != nil {
		return UnlockEstimate{}, ctx.Err()
	}
	const maxUTC = 253402300799 // last representable RFC 3339 second
	if b.Timestamp == 0 || b.Timestamp > maxUTC || wait > maxUTC-b.Timestamp {
		return UnlockEstimate{}, errors.New("invalid unlock time")
	}
	return UnlockEstimate{Blocks: n, At: time.Unix(int64(b.Timestamp+wait), 0).UTC(), Rough: rough}, nil
}
