package service

import (
	"context"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/scan"
)

type PoSBalanceSource interface {
	OverviewBalances(context.Context, int, common.Address) (PoSBalances, error)
}

type ProtocolAsset struct {
	AssetOverviewItem
	Protocol string `json:"protocol"`
	Role     string `json:"role"`
}

func (b PoSBalances) valid() bool {
	for _, n := range []*big.Int{b.Wallet, b.Principal, b.Rewards} {
		if n == nil || n.Sign() < 0 || n.BitLen() > 256 {
			return false
		}
	}
	return b.Block.Hash != (common.Hash{})
}

func (r *AssetOverview) addValue(item *AssetOverviewItem, row scan.AccountToken, amount *big.Int, now time.Time, total *big.Rat) {
	value, price, ok := quoteValue(row, amount, now)
	if !ok {
		r.ValuationStatus = "incomplete"
		item.ValuationStatus = "unavailable"
		return
	}
	unit, quoted := formatRat(price, 18), formatRat(value, 18)
	item.PriceQuote = &unit
	item.ValueQuote = &quoted
	item.ValuationStatus = "available"
	total.Add(total, value)
}

func (r *AssetOverview) addProtocolCFX(row scan.AccountToken, b PoSBalances, now time.Time, total *big.Rat) {
	for _, part := range []struct {
		role string
		n    *big.Int
	}{{"principal", b.Principal}, {"claimable_rewards", b.Rewards}} {
		if part.n.Sign() == 0 {
			continue
		}
		item := AssetOverviewItem{
			BalanceSource: "espace.rpc", Kind: "native", Address: "native",
			Name: row.Name, Symbol: "CFX", Decimals: 18,
			RawBalance: part.n.String(), Balance: formatUnits(part.n, 18),
			QuoteCurrency: "USDT", PriceSource: quoteSource(row), PriceUpdatedAt: row.PriceUpdatedAt,
		}
		r.addValue(&item, row, part.n, now, total)
		r.ProtocolAssets = append(r.ProtocolAssets, ProtocolAsset{AssetOverviewItem: item, Protocol: "pos_pool", Role: part.role})
	}
}
