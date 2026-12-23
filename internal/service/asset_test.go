package service

import (
	"context"
	"testing"
	"time"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/scan"
)

type fakeAssetSource struct {
	assets     []scan.AccountToken
	infos      []scan.TokenInfo
	called     bool
	infoCalled bool
}

func (f *fakeAssetSource) ListAccountTokens(context.Context, int, string) ([]scan.AccountToken, error) {
	f.called = true
	return f.assets, nil
}

func (f *fakeAssetSource) GetTokenInfos(context.Context, int, []string) ([]scan.TokenInfo, error) {
	f.infoCalled = true
	return f.infos, nil
}

func TestAssetServiceOverviewIncludesHeldTokensAndWhitelistFlags(t *testing.T) {
	now := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	updatedAt := now.Format(time.RFC3339)
	source := &fakeAssetSource{assets: []scan.AccountToken{
		{Type: "native", Amount: "1000000000000000000", Name: "Conflux Network Token", Symbol: "CFX", Decimals: 18, PriceInUSDT: "0.5", PriceSource: "test", PriceUpdatedAt: updatedAt},
		{Type: "ERC20", Contract: mainnetTokens[0].Address, Amount: "2000000000000000000", Name: mainnetTokens[0].Name, Symbol: mainnetTokens[0].Symbol, Decimals: mainnetTokens[0].Decimals, PriceInUSDT: "2", PriceSource: "test", PriceUpdatedAt: updatedAt},
		{Type: "ERC20", Contract: "0x1111111111111111111111111111111111111111", Amount: "300", Name: "Unknown", Symbol: "UNK", Decimals: 2, PriceInUSDT: "1", PriceSource: "test", PriceUpdatedAt: updatedAt},
	}}
	service := NewAssetService(source, fixedBalances(1, 0, 0))
	service.now = func() time.Time { return now }
	assets, err := service.GetAssetOverview(context.Background(), MainnetChainID, "0x672158893ce87d812befd2209bc1b7818fe48b2a")
	if err != nil {
		t.Fatal(err)
	}
	if assets.QuoteCurrency != "USDT" || len(assets.Assets) != 3 || assets.TotalQuote != "7.5" {
		t.Fatalf("unexpected overview: %+v", assets)
	}
	if assets.Assets[1].IsWhitelisted == nil || !*assets.Assets[1].IsWhitelisted || assets.Assets[2].IsWhitelisted == nil || *assets.Assets[2].IsWhitelisted {
		t.Fatalf("unexpected whitelist flags: %+v", assets.Assets)
	}
}

func TestAssetServiceOverviewKeepsZeroCFXAndOmitsZeroERC20(t *testing.T) {
	source := &fakeAssetSource{assets: []scan.AccountToken{
		{Type: "native", Amount: "0", Name: "Conflux Network Token", Symbol: "CFX", Decimals: 18},
		{Type: "ERC20", Contract: mainnetTokens[0].Address, Amount: "0", Name: mainnetTokens[0].Name, Symbol: mainnetTokens[0].Symbol, Decimals: mainnetTokens[0].Decimals},
	}}
	assets, err := NewAssetService(source, fixedBalances(0, 0, 0)).GetAssetOverview(context.Background(), MainnetChainID, "0x672158893ce87d812befd2209bc1b7818fe48b2a")
	if err != nil || len(assets.Assets) != 1 || assets.Assets[0].Kind != "native" || assets.Assets[0].Balance != "0" {
		t.Fatalf("unexpected zero balances: %+v, %v", assets, err)
	}
}

func TestAssetServiceOverviewRejectsInvalidAddressBeforeSourceCall(t *testing.T) {
	source := &fakeAssetSource{}
	if _, err := NewAssetService(source, fixedBalances(0, 0, 0)).GetAssetOverview(context.Background(), MainnetChainID, "not-an-address"); err == nil {
		t.Fatal("invalid address must fail")
	}
	if source.called {
		t.Fatal("source must not be called for invalid address")
	}
}

func TestAssetServiceOverviewUsesChainWhenScanOmitsCFX(t *testing.T) {
	source := &fakeAssetSource{assets: []scan.AccountToken{{
		Type: "ERC20", Contract: mainnetTokens[0].Address, Amount: "1", Name: mainnetTokens[0].Name, Symbol: mainnetTokens[0].Symbol, Decimals: mainnetTokens[0].Decimals,
	}}}
	overview, err := NewAssetService(source, fixedBalances(123, 0, 0)).GetAssetOverview(context.Background(), MainnetChainID, "0x672158893ce87d812befd2209bc1b7818fe48b2a")
	if err != nil || len(overview.Assets) != 2 || overview.Assets[0].Kind != "native" || overview.Assets[0].Balance != "123" {
		t.Fatalf("missing Scan CFX must use RPC balance: %+v, %v", overview, err)
	}
}

func TestAssetServiceOverviewEnrichesMissingTokenInfo(t *testing.T) {
	source := &fakeAssetSource{
		assets: []scan.AccountToken{
			{Type: "native", Amount: "0", Symbol: "CFX", Decimals: 18},
			{Type: "ERC20", Contract: "0x1111111111111111111111111111111111111111", Amount: "1", Decimals: 6},
		},
		infos: []scan.TokenInfo{{Contract: "0x1111111111111111111111111111111111111111", Name: "Enriched", Symbol: "ENR", Decimals: 6}},
	}
	overview, err := NewAssetService(source, fixedBalances(0, 0, 0)).GetAssetOverview(context.Background(), MainnetChainID, "0x672158893ce87d812befd2209bc1b7818fe48b2a")
	if err != nil || !source.infoCalled || len(overview.Assets) != 2 || overview.Assets[1].Name != "Enriched" || overview.Assets[1].Symbol != "ENR" {
		t.Fatalf("unexpected enrichment: %+v, called=%v, err=%v", overview, source.infoCalled, err)
	}
}

func TestAssetServiceOverviewPreservesZeroTokenDecimals(t *testing.T) {
	const contract = "0x1111111111111111111111111111111111111111"
	source := &fakeAssetSource{
		assets: []scan.AccountToken{
			{Type: "native", Amount: "0", Symbol: "CFX", Decimals: 18},
			{Type: "ERC20", Contract: contract, Amount: "1"},
		},
		infos: []scan.TokenInfo{{Contract: contract, Name: "Zero Decimal", Symbol: "ZERO", Decimals: 18}},
	}
	overview, err := NewAssetService(source, fixedBalances(0, 0, 0)).GetAssetOverview(context.Background(), MainnetChainID, "0x672158893ce87d812befd2209bc1b7818fe48b2a")
	if err != nil || len(overview.Assets) != 2 || overview.Assets[1].Decimals != 0 || overview.Assets[1].Balance != "1" {
		t.Fatalf("zero token decimals must be preserved: %+v, %v", overview, err)
	}
}

func TestAssetServiceOverviewRequiresReliablePositiveQuote(t *testing.T) {
	now := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	updatedAt := now.Format(time.RFC3339)
	source := &fakeAssetSource{assets: []scan.AccountToken{
		{Type: "native", Amount: "0", Symbol: "CFX", Decimals: 18, PriceInUSDT: "0", PriceSource: "test", PriceUpdatedAt: updatedAt},
		{Type: "ERC20", Contract: mainnetTokens[0].Address, Amount: "1", Name: mainnetTokens[0].Name, Symbol: mainnetTokens[0].Symbol, Decimals: mainnetTokens[0].Decimals, PriceInUSDT: "1", PriceUpdatedAt: updatedAt},
	}}
	service := NewAssetService(source, fixedBalances(1, 0, 0))
	service.now = func() time.Time { return now }
	overview, err := service.GetAssetOverview(context.Background(), MainnetChainID, "0x672158893ce87d812befd2209bc1b7818fe48b2a")
	if err != nil || overview.ValuationStatus != "incomplete" || overview.TotalQuote != "0" || overview.Assets[0].ValuationStatus != "unavailable" || overview.Assets[1].ValuationStatus != "unavailable" {
		t.Fatalf("unreliable quotes must remain unavailable: %+v, %v", overview, err)
	}
}

func TestAssetServiceOverviewRejectsStaleQuote(t *testing.T) {
	now := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	source := &fakeAssetSource{assets: []scan.AccountToken{
		{Type: "native", Amount: "0", Symbol: "CFX", Decimals: 18, PriceInUSDT: "1", PriceSource: "test", PriceUpdatedAt: now.Add(-25 * time.Hour).Format(time.RFC3339)},
	}}
	service := NewAssetService(source, fixedBalances(1, 0, 0))
	service.now = func() time.Time { return now }
	overview, err := service.GetAssetOverview(context.Background(), MainnetChainID, "0x672158893ce87d812befd2209bc1b7818fe48b2a")
	if err != nil || overview.ValuationStatus != "incomplete" || overview.Assets[0].ValuationStatus != "unavailable" {
		t.Fatalf("stale quote must remain unavailable: %+v, %v", overview, err)
	}
}

func TestAssetServiceOverviewRejectsConflictingDuplicate(t *testing.T) {
	source := &fakeAssetSource{assets: []scan.AccountToken{
		{Type: "native", Amount: "0", Symbol: "CFX", Decimals: 18},
		{Type: "native", Amount: "1", Symbol: "CFX", Decimals: 18},
	}}
	if _, err := NewAssetService(source, fixedBalances(0, 0, 0)).GetAssetOverview(context.Background(), MainnetChainID, "0x672158893ce87d812befd2209bc1b7818fe48b2a"); err == nil {
		t.Fatal("conflicting duplicate balances must fail")
	}
}

func TestAssetServiceOverviewKeepsSameSymbolContractsSeparate(t *testing.T) {
	source := &fakeAssetSource{assets: []scan.AccountToken{
		{Type: "native", Amount: "0", Symbol: "CFX", Decimals: 18},
		{Type: "ERC20", Contract: "0x1111111111111111111111111111111111111111", Amount: "1", Name: "USDC One", Symbol: "USDC", Decimals: 6},
		{Type: "ERC20", Contract: "0x2222222222222222222222222222222222222222", Amount: "2", Name: "USDC Two", Symbol: "USDC", Decimals: 6},
	}}
	overview, err := NewAssetService(source, fixedBalances(0, 0, 0)).GetAssetOverview(context.Background(), MainnetChainID, "0x672158893ce87d812befd2209bc1b7818fe48b2a")
	if err != nil || len(overview.Assets) != 3 || overview.Assets[1].Symbol != overview.Assets[2].Symbol || overview.Assets[1].Address == overview.Assets[2].Address {
		t.Fatalf("same-symbol contracts must remain separate: %+v, %v", overview, err)
	}
}

func TestAssetServiceOverviewIgnoresNFTRows(t *testing.T) {
	source := &fakeAssetSource{assets: []scan.AccountToken{
		{Type: "native", Amount: "0", Symbol: "CFX", Decimals: 18},
		{Type: "ERC721", Contract: "0x1111111111111111111111111111111111111111", Amount: "1", Symbol: "NFT"},
	}}
	overview, err := NewAssetService(source, fixedBalances(0, 0, 0)).GetAssetOverview(context.Background(), MainnetChainID, "0x672158893ce87d812befd2209bc1b7818fe48b2a")
	if err != nil || len(overview.Assets) != 1 || overview.Assets[0].Kind != "native" {
		t.Fatalf("unexpected NFT filtering: %+v, %v", overview, err)
	}
}
