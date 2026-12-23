package service

import (
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/postest"
)

func TestPoSOverlap(t *testing.T) {
	n := big.NewInt
	if got := unstakeVotes(n(5), n(3), n(2)); got.Cmp(n(3)) != 0 {
		t.Fatal(got)
	}
	if got := unstakeVotes(n(5), n(3), n(6)); got.Sign() != 0 {
		t.Fatal(got)
	}
	huge := new(big.Int).Lsh(n(1), 70)
	if got := unstakeVotes(huge, huge, n(1)); got.Cmp(new(big.Int).Sub(huge, n(1))) != 0 {
		t.Fatal(got)
	}
}

func TestPoSPositions(t *testing.T) {
	pools, _ := pospool.Pools(71)
	addr := common.HexToAddress("0x5")
	src := &postest.RPC{}
	s := NewPoSService(src, nil)
	got, err := s.GetPoSPoolPositions(t.Context(), 71, addr, nil)
	if err != nil || len(got.Positions) != 2 {
		t.Fatal(got, err)
	}
	row := got.Positions[0]
	if row.Principal.Staked != postest.Drip(5000).String() || row.Principal.Unstaking != postest.Drip(1000).String() || row.Principal.Unlocked != postest.Drip(3000).String() || row.Limits.Unstake != postest.Drip(3000).String() || row.Limits.WithdrawPrincipal != postest.Drip(2000).String() {
		t.Fatal(row)
	}
	src.ExtraLock = true
	got, err = s.GetPoSPoolPositions(t.Context(), 71, addr, &pools[1].Address)
	if err != nil || len(got.Positions) != 1 || got.Positions[0].Pool != pools[1].Address.Hex() || got.Positions[0].Limits.Unstake != postest.Drip(2000).String() {
		t.Fatal(got, err)
	}
	src.Zero = true
	got, err = s.GetPoSPoolPositions(t.Context(), 71, addr, nil)
	if err != nil || got.Positions[0].ClaimableRewards != "500000000000000000" || got.Positions[0].Principal.Staked != "0" {
		t.Fatal(got, err)
	}
	src.Zero = false
	b, err := s.OverviewBalances(t.Context(), 71, addr)
	if err != nil || b.Principal.Cmp(postest.Drip(18000)) != 0 || b.Rewards.Cmp(postest.Drip(1)) != 0 {
		t.Fatal(b, err)
	}
}

func TestPoSPoolSelection(t *testing.T) {
	main, _ := pospool.Pools(1030)
	test, _ := pospool.Pools(71)
	for addr, hint := range map[common.Address]string{test[0].Address: "network", main[2].Address: "liquid", common.HexToAddress("0x5"): "allowlist"} {
		_, err := NewPoSService(nil, nil).GetPoSPoolPositions(t.Context(), 1030, common.HexToAddress("0x7"), &addr)
		if err == nil || !strings.Contains(err.Error(), hint) {
			t.Fatal(addr, err)
		}
	}
}
