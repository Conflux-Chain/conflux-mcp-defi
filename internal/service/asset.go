package service

import (
	"context"
	"errors"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/scan"
)

const priceMaxAge = 24 * time.Hour

type AssetService struct {
	source scan.AssetSource
	pools  PoSBalanceSource
	now    func() time.Time
}

func NewAssetService(source scan.AssetSource, pools PoSBalanceSource) *AssetService {
	return &AssetService{source: source, pools: pools, now: time.Now}
}

func (s *AssetService) ListWhitelistedTokens(chainID int) ([]Token, error) {
	return ListWhitelistedTokens(chainID)
}

type AssetOverview struct {
	ChainID          int                 `json:"chainId"`
	Address          string              `json:"address"`
	BalanceSource    string              `json:"balanceSource"`
	QueriedAt        string              `json:"queriedAt"`
	CoverageStatus   string              `json:"coverageStatus"`
	QuoteCurrency    string              `json:"quoteCurrency"`
	Assets           []AssetOverviewItem `json:"assets"`
	ProtocolAssets   []ProtocolAsset     `json:"protocolAssets"`
	WalletTotalQuote string              `json:"walletTotalQuote"`
	BlockNumber      string              `json:"blockNumber"`
	BlockHash        string              `json:"blockHash"`
	TotalQuote       string              `json:"totalQuote"`
	ValuationStatus  string              `json:"valuationStatus"`
}

type AssetOverviewItem struct {
	BalanceSource   string  `json:"balanceSource"`
	Kind            string  `json:"kind"`
	Address         string  `json:"address"`
	Name            string  `json:"name"`
	Symbol          string  `json:"symbol"`
	Decimals        uint8   `json:"decimals"`
	RawBalance      string  `json:"rawBalance"`
	Balance         string  `json:"balance"`
	QuoteCurrency   string  `json:"quoteCurrency"`
	IsWhitelisted   *bool   `json:"isWhitelisted,omitempty"`
	PriceQuote      *string `json:"priceQuote,omitempty"`
	ValueQuote      *string `json:"valueQuote,omitempty"`
	ValuationStatus string  `json:"valuationStatus"`
	PriceSource     string  `json:"priceSource,omitempty"`
	PriceUpdatedAt  string  `json:"priceUpdatedAt,omitempty"`
}

func (s *AssetService) GetAssetOverview(ctx context.Context, chainID int, address string) (AssetOverview, error) {
	if _, err := ListWhitelistedTokens(chainID); err != nil {
		return AssetOverview{}, err
	}
	if !isEVMAddress(address) {
		return AssetOverview{}, errors.New("invalid address")
	}
	if s.source == nil || s.pools == nil {
		return AssetOverview{}, errors.New("asset source is unavailable")
	}
	normalized := common.HexToAddress(address).Hex()
	rows, err := s.source.ListAccountTokens(ctx, chainID, normalized)
	if err != nil {
		return AssetOverview{}, err
	}
	rows = ensureNativeCFX(rows)
	rows, err = s.enrichMissingInfo(ctx, chainID, rows)
	if err != nil {
		return AssetOverview{}, err
	}
	// Finish external index lookups before the canonical block check.
	snapshot, err := s.pools.OverviewBalances(ctx, chainID, common.HexToAddress(address))
	if err != nil || !snapshot.valid() {
		return AssetOverview{}, errors.New("cannot verify complete CFX and PoS balances, retry")
	}
	whitelist, err := whitelistByAddress(chainID)
	if err != nil {
		return AssetOverview{}, err
	}
	now := s.now()
	result := AssetOverview{
		ChainID:         chainID,
		Address:         normalized,
		BalanceSource:   "mixed",
		BlockNumber:     strconv.FormatUint(snapshot.Block.Number, 10),
		BlockHash:       snapshot.Block.Hash.Hex(),
		ProtocolAssets:  []ProtocolAsset{},
		QueriedAt:       now.UTC().Format(time.RFC3339Nano),
		CoverageStatus:  "indexed_may_be_incomplete",
		QuoteCurrency:   "USDT",
		ValuationStatus: "complete",
	}
	seen := make(map[string]scan.AccountToken)
	walletTotal, protocolTotal := new(big.Rat), new(big.Rat)
	for _, row := range rows {
		if row.Type != "native" && row.Type != "ERC20" {
			continue
		}
		kind, key, err := normalizeAssetRow(row)
		if err != nil {
			return AssetOverview{}, err
		}
		if previous, ok := seen[key]; ok {
			if previous.Amount != row.Amount {
				return AssetOverview{}, errors.New("duplicate asset has conflicting balances")
			}
			continue
		}
		seen[key] = row
		source := "confluxscan.account.tokens"
		if kind == "native" {
			row.Amount = snapshot.Wallet.String()
			row.Decimals = 18
			row.Symbol = "CFX"
			source = "espace.rpc"
			result.addProtocolCFX(row, snapshot, now, protocolTotal)
		}
		amount, ok := new(big.Int).SetString(row.Amount, 10)
		if !ok || amount.Sign() < 0 {
			return AssetOverview{}, errors.New("asset balance is invalid")
		}
		if kind != "native" && amount.Sign() == 0 {
			continue
		}
		item := AssetOverviewItem{
			BalanceSource:   source,
			Kind:            kind,
			Address:         key,
			Name:            row.Name,
			Symbol:          row.Symbol,
			Decimals:        row.Decimals,
			RawBalance:      amount.String(),
			Balance:         formatUnits(amount, row.Decimals),
			QuoteCurrency:   "USDT",
			ValuationStatus: "unavailable",
			PriceSource:     quoteSource(row),
			PriceUpdatedAt:  row.PriceUpdatedAt,
		}
		if kind != "native" {
			flag := whitelist[strings.ToLower(row.Contract)]
			item.IsWhitelisted = &flag
		}
		result.addValue(&item, row, amount, now, walletTotal)
		result.Assets = append(result.Assets, item)
	}
	result.WalletTotalQuote = formatRat(walletTotal, 18)
	result.TotalQuote = formatRat(new(big.Rat).Add(walletTotal, protocolTotal), 18)
	return result, nil
}

func ensureNativeCFX(rows []scan.AccountToken) []scan.AccountToken {
	for i := range rows {
		if rows[i].Type != "native" {
			continue
		}
		if rows[i].Name == "" {
			rows[i].Name = "Conflux Network Token"
		}
		if rows[i].Symbol == "" {
			rows[i].Symbol = "CFX"
		}
		if rows[i].Decimals == 0 {
			rows[i].Decimals = 18
		}
		return rows
	}
	return append([]scan.AccountToken{{
		Type:     "native",
		Amount:   "0",
		Name:     "Conflux Network Token",
		Symbol:   "CFX",
		Decimals: 18,
	}}, rows...)
}

func (s *AssetService) enrichMissingInfo(ctx context.Context, chainID int, rows []scan.AccountToken) ([]scan.AccountToken, error) {
	var contracts []string
	seen := make(map[string]bool)
	for _, row := range rows {
		if row.Type == "ERC20" && (row.Name == "" || row.Symbol == "") {
			key := strings.ToLower(row.Contract)
			if !seen[key] {
				seen[key] = true
				contracts = append(contracts, row.Contract)
			}
		}
	}
	if len(contracts) == 0 {
		return rows, nil
	}
	infos, err := s.source.GetTokenInfos(ctx, chainID, contracts)
	if err != nil {
		return nil, err
	}
	byAddress := make(map[string]scan.TokenInfo, len(infos))
	for _, info := range infos {
		byAddress[strings.ToLower(info.Contract)] = info
	}
	for i := range rows {
		info, ok := byAddress[strings.ToLower(rows[i].Contract)]
		if !ok || info.Error != "" {
			continue
		}
		if rows[i].Name == "" {
			rows[i].Name = info.Name
		}
		if rows[i].Symbol == "" {
			rows[i].Symbol = info.Symbol
		}
		if rows[i].PriceInUSDT == "" {
			rows[i].PriceInUSDT = info.PriceInUSDT
			rows[i].PriceSource = info.PriceSource
			rows[i].PriceUpdatedAt = info.PriceUpdatedAt
		}
	}
	return rows, nil
}

func whitelistByAddress(chainID int) (map[string]bool, error) {
	tokens, err := ListWhitelistedTokens(chainID)
	if err != nil {
		return nil, err
	}
	result := make(map[string]bool, len(tokens))
	for _, token := range tokens {
		result[strings.ToLower(token.Address)] = true
	}
	return result, nil
}

func isEVMAddress(address string) bool {
	return strings.HasPrefix(address, "0x") && len(address) == 42 && common.IsHexAddress(address)
}

func normalizeAssetRow(row scan.AccountToken) (kind, key string, err error) {
	switch row.Type {
	case "native":
		return "native", "native", nil
	case "ERC20":
		if !isEVMAddress(row.Contract) {
			return "", "", errors.New("asset contract address is invalid")
		}
		return "ERC20", common.HexToAddress(row.Contract).Hex(), nil
	default:
		return "", "", errors.New("unsupported asset type")
	}
}

func quoteValue(row scan.AccountToken, amount *big.Int, now time.Time) (value, price *big.Rat, available bool) {
	price, ok := new(big.Rat).SetString(row.PriceInUSDT)
	if !ok || price.Sign() <= 0 || quoteSource(row) == "" || row.PriceUpdatedAt == "" {
		return nil, nil, false
	}
	updated, err := time.Parse(time.RFC3339, row.PriceUpdatedAt)
	if err != nil || now.Sub(updated) > priceMaxAge || updated.After(now.Add(5*time.Minute)) {
		return nil, nil, false
	}
	base := new(big.Rat).SetInt(amount)
	base.Quo(base, new(big.Rat).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(row.Decimals)), nil)))
	return new(big.Rat).Mul(base, price), price, true
}

func quoteSource(row scan.AccountToken) string {
	if source := strings.TrimSpace(row.PriceSource); source != "" {
		return source
	}
	return strings.TrimSpace(row.QuoteURL)
}

func formatUnits(amount *big.Int, decimals uint8) string {
	text := amount.String()
	if decimals == 0 {
		return text
	}
	width := int(decimals)
	if len(text) <= width {
		text = strings.Repeat("0", width+1-len(text)) + text
	}
	point := len(text) - width
	return strings.TrimRight(strings.TrimRight(text[:point]+"."+text[point:], "0"), ".")
}

func formatRat(value *big.Rat, decimals int) string {
	text := value.FloatString(decimals)
	return strings.TrimRight(strings.TrimRight(text, "0"), ".")
}
