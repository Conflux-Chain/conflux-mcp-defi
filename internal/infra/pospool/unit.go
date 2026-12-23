package pospool

import (
	"context"
	"errors"

	"github.com/ethereum/go-ethereum/accounts/abi"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

// VerifyUnits runs separately from the position reads at the same canonical
// block. The temporary balance changes in the simulation cannot affect them.
func (c *Client) VerifyUnits(ctx context.Context, id int, b rpc.Block, pools []Pool) error {
	if len(pools) == 0 {
		return nil
	}
	allowed, err := Pools(id)
	if err != nil {
		return err
	}
	var calls []rpc.Call3Value
	for _, p := range pools {
		found := false
		for _, v := range allowed {
			if v.Address == p.Address && v.Type == Standard && p.Unit != nil && p.Unit.Cmp(v.Unit) == 0 {
				found = true
				break
			}
		}
		if !found {
			return errors.New("unsupported staking unit or pool")
		}
		data := voteData("increaseStake(uint64)", 1)
		calls = append(calls, rpc.Call3Value{Target: p.Address, AllowFailure: true, Value: cfx(1), CallData: data}, rpc.Call3Value{Target: p.Address, AllowFailure: true, Value: p.Unit, CallData: data})
	}
	results, err := rpc.Aggregate3Value(ctx, c.source, id, b.Hash, multicall, calls)
	if err != nil {
		return errors.New("cannot verify PoS voting unit")
	}
	for i := 0; i < len(results); i += 2 {
		negative, positive := results[i], results[i+1]
		reason, err := abi.UnpackRevert(negative.ReturnData)
		// Match the deployment's known precondition, never derive a price from text.
		if negative.Success || err != nil || reason != "msg.value should be votePower * 1000 ether" || !positive.Success || len(positive.ReturnData) != 0 {
			return errors.New("PoS voting unit could not be confirmed")
		}
	}
	return nil
}
