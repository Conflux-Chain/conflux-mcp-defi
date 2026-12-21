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
	service := NewAssetService(source)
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
	assets, err := NewAssetService(source).GetAssetOverview(context.Background(), MainnetChainID, "0x672158893ce87d812befd2209bc1b7818fe48b2a")
	if err != nil || len(assets.Assets) != 1 || assets.Assets[0].Kind != "native" || assets.Assets[0].Balance != "0" {
		t.Fatalf("unexpected zero balances: %+v, %v", assets, err)
	}
}

func TestAssetServiceOverviewRejectsInvalidAddressBeforeSourceCall(t *testing.T) {
	source := &fakeAssetSource{}
	if _, err := NewAssetService(source).GetAssetOverview(context.Background(), MainnetChainID, "not-an-address"); err == nil {
		t.Fatal("invalid address must fail")
	}
	if source.called {
		t.Fatal("source must not be called for invalid address")
	}
}

func TestAssetServiceOverviewSynthesizesZeroCFXWhenScanOmitsIt(t *testing.T) {
	source := &fakeAssetSource{assets: []scan.AccountToken{{
		Type: "ERC20", Contract: mainnetTokens[0].Address, Amount: "1", Name: mainnetTokens[0].Name, Symbol: mainnetTokens[0].Symbol, Decimals: mainnetTokens[0].Decimals,
	}}}
	overview, err := NewAssetService(source).GetAssetOverview(context.Background(), MainnetChainID, "0x672158893ce87d812befd2209bc1b7818fe48b2a")
	if err != nil || len(overview.Assets) != 2 || overview.Assets[0].Kind != "native" || overview.Assets[0].RawBalance != "0" {
		t.Fatalf("missing CFX must be represented as zero balance: %+v, %v", overview, err)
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
	overview, err := NewAssetService(source).GetAssetOverview(context.Background(), MainnetChainID, "0x672158893ce87d812befd2209bc1b7818fe48b2a")
	if err != nil || !source.infoCalled || len(overview.Assets) != 2 || overview.Assets[1].Name != "Enriched" || overview.Assets[1].Symbol != "ENR" {
		t.Fatalf("unexpected enrichment: %+v, called=%v, err=%v", overview, source.infoCalled, err)
	}
}

func TestAssetServiceOverviewIgnoresNFTRows(t *testing.T) {
	source := &fakeAssetSource{assets: []scan.AccountToken{
		{Type: "native", Amount: "0", Symbol: "CFX", Decimals: 18},
		{Type: "ERC721", Contract: "0x1111111111111111111111111111111111111111", Amount: "1", Symbol: "NFT"},
	}}
	overview, err := NewAssetService(source).GetAssetOverview(context.Background(), MainnetChainID, "0x672158893ce87d812befd2209bc1b7818fe48b2a")
	if err != nil || len(overview.Assets) != 1 || overview.Assets[0].Kind != "native" {
		t.Fatalf("unexpected NFT filtering: %+v, %v", overview, err)
	}
}
