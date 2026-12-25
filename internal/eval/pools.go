package eval

import (
	"bytes"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
)

func (b *builder) pools() {
	d := &b.data
	owner := common.HexToAddress(b.input.Owner)
	if d.EmptyPositions {
		pools, err := pospool.Pools(b.chainID)
		if err != nil {
			b.err = err
			return
		}
		for _, p := range pools {
			if p.Type != pospool.Standard {
				continue
			}
			d.Pools = append(d.Pools, poolData{Address: lower(p.Address), Unit: p.Unit.String(), UserSummary: []string{"0", "0", "0", "0", "0", "0"}, UserInterest: "0", WithdrawableCFX: "0"})
		}
	}
	for _, p := range d.Pools {
		b.code(p.Address)
		if len(p.UserSummary) > 0 {
			var summary bytes.Buffer
			for _, v := range p.UserSummary {
				summary.Write(pack(b.numberOf(v)))
			}
			b.view("espace", p.Address, calldata("userSummary(address)", owner), summary.Bytes())
			b.view("espace", p.Address, calldata("userInterest(address)", owner), pack(b.numberOf(p.UserInterest)))
			b.view("espace", p.Address, calldata("userLockInfo(address)", owner), make([]byte, 64))
			b.view("espace", p.Address, calldata("withdrawableCfx()"), pack(b.numberOf(p.WithdrawableCFX)))
		}
		if p.PoolAPY != "" {
			b.view("espace", p.Address, calldata("poolAPY()"), pack(b.numberOf(p.PoolAPY)))
			b.view("espace", p.Address, calldata("userShareRatio()"), pack(b.numberOf(p.UserShareRatio)))
		}
		// One simulated vote accepts the pool unit and reverts at one CFX.
		tx := callParams{To: p.Address, Data: hexutil.Encode(calldata("increaseStake(uint64)", big.NewInt(1))), Value: quantity(b.numberOf(p.Unit))}
		b.put("espace", "eth_call", "0x", tx)
		tx.Value = hexutil.EncodeUint64(1_000_000_000_000_000_000)
		reason := calldata("Error(string)", "msg.value should be votePower * 1000 ether")
		k := b.put("espace", "eth_call", hexutil.Encode(reason), tx)
		b.supported[k] = true
	}

	core := d.Core
	if core.Epoch == "" {
		return
	}
	b.epoch = core.Epoch
	b.put("core", "cfx_getStatus", map[string]string{"chainId": hexutil.EncodeUint64(uint64(core.ChainID))})
	b.put("core", "cfx_epochNumber", core.Epoch, "latest_state")
	b.view("core", core.Bridge, calldata("eSpacePoolAddress()"), pack(common.HexToAddress(core.ESpacePool)))
	b.view("core", core.Bridge, calldata("poolAddress()"), pack(common.HexToAddress(core.Pool)))
	for _, p := range d.Pools {
		if p.Address == core.ESpacePool {
			b.view("core", core.Pool, calldata("_userShareRatio(address)", common.HexToAddress(core.Bridge)), pack(b.numberOf(p.CoreUserShareRatio)))
		}
	}
	// Unavailable indicators on liquid pools are explicit failed reads.
	for _, c := range d.UnavailableCalls {
		var args []any
		if c.Arg != "" {
			args = append(args, common.HexToAddress(c.Arg))
		}
		k := b.view(c.Source, c.To, calldata(c.Signature, args...), nil)
		b.supported[k] = true
	}
}
