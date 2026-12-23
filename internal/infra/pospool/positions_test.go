package pospool

import (
	"bytes"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/postest"
)

func TestPoSSelectedAccounts(t *testing.T) {
	pools, _ := Pools(71)
	owner := common.HexToAddress("0x123")
	src := &postest.RPC{PoolRewards: map[common.Address]*big.Int{pools[0].Address: cfx(3), pools[1].Address: cfx(5)}}
	snap, err := NewClient(src).Snapshot(t.Context(), 71, owner, pools, Overview)
	if err != nil || len(src.Subcalls) != 9 || snap.Rows[0].Rewards.Cmp(cfx(3)) != 0 || snap.Rows[1].Rewards.Cmp(cfx(5)) != 0 {
		t.Fatal(snap, err)
	}
	check := func(i int, target common.Address, value *big.Int, data []byte) {
		t.Helper()
		req := src.Subcalls[i]
		if req.Target != target || req.AllowFailure != (value != nil) || !bytes.Equal(req.Data, data) || value != nil && (req.Value == nil || req.Value.Cmp(value) != 0) {
			t.Fatal(i, req)
		}
	}
	for i, p := range pools {
		check(2*i, p.Address, nil, callData("userSummary(address)", owner.Bytes()))
		check(2*i+1, p.Address, nil, callData("userInterest(address)", owner.Bytes()))
		check(5+2*i, p.Address, cfx(1), voteData("increaseStake(uint64)", 1))
		check(6+2*i, p.Address, cfx(1000), voteData("increaseStake(uint64)", 1))
	}
	check(4, multicall, nil, callData("getEthBalance(address)", owner.Bytes()))
}

func TestPoSSnapshot(t *testing.T) {
	pools, _ := Pools(71)
	for _, tc := range []struct {
		mode            ReadMode
		count, n, units int
	}{{Details, 2, 8, 1}, {Overview, 2, 5, 1}, {Details, 1, 4, 1}, {Overview, 1, 3, 0}} {
		src := &postest.RPC{Zero: tc.units == 0}
		s, err := NewClient(src).Snapshot(t.Context(), 71, common.HexToAddress("0x5"), pools[:tc.count], tc.mode)
		if err != nil || len(s.Rows) != tc.count || src.Calls != 1 || src.Items != tc.n || src.Simulations != tc.units {
			t.Fatal(tc, s, src, err)
		}
		if tc.mode == Overview && s.Wallet.Cmp(cfx(500)) != 0 {
			t.Fatal(s.Wallet)
		}
	}
}

func TestPoSRejectIncomplete(t *testing.T) {
	pools, _ := Pools(71)
	for _, mode := range []string{"contradiction", "reorg", "empty", "revert", "truncated", "invalid", "timeout", "unit"} {
		src := &postest.RPC{Fault: mode}
		for _, kind := range []ReadMode{Details, Overview} {
			s, err := NewClient(src).Snapshot(t.Context(), 71, common.HexToAddress("0x1"), pools, kind)
			if err == nil || len(s.Rows) != 0 {
				t.Fatal(mode, s, err)
			}
		}
	}
}
