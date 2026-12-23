package service

import (
	"context"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/scan"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/postest"
)

type fixedPoS struct{ PoSBalances }

func (f fixedPoS) OverviewBalances(context.Context, int, common.Address) (PoSBalances, error) {
	return f.PoSBalances, nil
}

func fixedBalances(wallet, principal, rewards int64) fixedPoS {
	return fixedPoS{PoSBalances{Block: rpc.Block{Number: 15, Hash: common.HexToHash("0x10"), Timestamp: 22}, Wallet: postest.Drip(wallet), Principal: postest.Drip(principal), Rewards: postest.Drip(rewards)}}
}

func TestAssetPoSTotal(t *testing.T) {
	addr := common.HexToAddress("0x5").Hex()
	native := scan.AccountToken{Type: "native", Amount: postest.Drip(5500).String(), Decimals: 18, PriceInUSDT: "0.5", PriceSource: "test", PriceUpdatedAt: time.Now().UTC().Format(time.RFC3339)}
	for _, tc := range []struct {
		wallet, principal, rewards int64
		want, walletQuote          string
		n                          int
	}{
		{500, 5000, 25, "2762.5", "250", 2},
		{1499, 4000, 25, "2762", "749.5", 2},
		{1523, 4000, 0, "2761.5", "761.5", 1},
		{500, 0, 0, "250", "250", 0},
	} {
		src := &fakeAssetSource{assets: []scan.AccountToken{native}}
		got, err := NewAssetService(src, fixedBalances(tc.wallet, tc.principal, tc.rewards)).GetAssetOverview(t.Context(), 1030, addr)
		if err != nil || got.TotalQuote != tc.want || got.WalletTotalQuote != tc.walletQuote || len(got.ProtocolAssets) != tc.n || got.ProtocolAssets == nil || got.BalanceSource != "mixed" || got.BlockNumber != "15" || got.Assets[0].BalanceSource != "espace.rpc" || got.ValuationStatus != "complete" {
			t.Fatal(tc, got, err)
		}
	}
	native.PriceInUSDT = ""
	token := scan.AccountToken{Type: "ERC20", Contract: "0xa11ad495c3bf53c19368313a894ba49bc26e7f92", Amount: postest.Drip(2).String(), Decimals: 18, Symbol: "cCFX", Name: "Compound", PriceInUSDT: "3", PriceSource: "test", PriceUpdatedAt: native.PriceUpdatedAt}
	src := &fakeAssetSource{assets: []scan.AccountToken{native, token, token}}
	got, err := NewAssetService(src, fixedBalances(500, 5000, 25)).GetAssetOverview(t.Context(), 1030, addr)
	if err != nil || got.TotalQuote != "6" || got.WalletTotalQuote != "6" || got.ValuationStatus != "incomplete" || len(got.Assets) != 2 || len(got.ProtocolAssets) != 2 || got.ProtocolAssets[1].Balance != "25" || got.ProtocolAssets[1].Role != "claimable_rewards" || got.ProtocolAssets[0].PriceQuote != nil {
		t.Fatal(got, err)
	}
}

type reorgDuringScan struct {
	fakeAssetSource
	r *postest.RPC
}

func (src *reorgDuringScan) ListAccountTokens(context.Context, int, string) ([]scan.AccountToken, error) {
	src.r.Fault = "reorg"
	return nil, nil
}

func TestAssetPoSLateReorg(t *testing.T) {
	src := &reorgDuringScan{r: &postest.RPC{}}
	got, err := NewAssetService(src, NewPoSService(src.r, nil)).GetAssetOverview(t.Context(), 71, common.HexToAddress("0x1").Hex())
	if err == nil || got.TotalQuote != "" {
		t.Fatal("snapshot became non-canonical during Scan lookup")
	}
}

func TestAssetPoSFailure(t *testing.T) {
	for _, fault := range []string{"timeout", "revert", "empty", "invalid", "unit", "reorg"} {
		s := NewAssetService(&fakeAssetSource{}, NewPoSService(&postest.RPC{Fault: fault}, nil))
		got, err := s.GetAssetOverview(t.Context(), 71, common.HexToAddress("0x5").Hex())
		if err == nil || got.Assets != nil || got.TotalQuote != "" {
			t.Fatal(fault, got, err)
		}
	}
}
