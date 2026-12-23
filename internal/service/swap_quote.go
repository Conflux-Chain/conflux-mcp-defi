package service

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
)

type SwapService struct {
	client *swappi.Client
	source infrarpc.Caller
}

func NewSwapService(client *swappi.Client, source infrarpc.Caller) *SwapService {
	return &SwapService{client: client, source: source}
}

type SwapQuoteRequest struct {
	ChainID             int
	TokenIn, TokenOut   string
	AmountIn, AmountOut *big.Int
}

type SwapQuote struct {
	ChainID      int    `json:"chainId"`
	DEX          string `json:"dex"`
	TokenIn      string `json:"tokenIn"`
	TokenOut     string `json:"tokenOut"`
	AmountIn     string `json:"amountIn,omitempty"`
	AmountOut    string `json:"amountOut,omitempty"`
	QuotedAmount string `json:"quotedAmount"`
}

type SwapWarning struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type SwapRoute struct {
	Path               []string `json:"path"`
	Pools              []string `json:"pools,omitempty"`
	Fees               []uint32 `json:"fees,omitempty"`
	AmountIn           string   `json:"amountIn"`
	AmountOut          string   `json:"amountOut"`
	PriceImpactPercent string   `json:"priceImpactPercent"`
}
type SwapOffer struct {
	Quote              SwapQuote     `json:"quote"`
	Routes             []SwapRoute   `json:"routes"`
	PriceImpactPercent string        `json:"priceImpactPercent"`
	QuotedAt           uint64        `json:"quotedAt"`
	BlockNumber        string        `json:"blockNumber"`
	BlockHash          string        `json:"blockHash"`
	Warnings           []SwapWarning `json:"warnings"`
}
type SwapFailure struct {
	DEX    string `json:"dex"`
	Reason string `json:"reason"`
}
type SwapQuotes struct {
	ChainID  int           `json:"chainId"`
	Quotes   []SwapOffer   `json:"quotes"`
	Failures []SwapFailure `json:"failures,omitempty"`
}

func (s *SwapService) QuoteSwap(ctx context.Context, req SwapQuoteRequest) (SwapQuotes, error) {
	d, err := swappi.DeploymentFor(req.ChainID)
	if err != nil {
		return SwapQuotes{}, err
	}
	in, out := swapToken(req.TokenIn, d.WCFX), swapToken(req.TokenOut, d.WCFX)
	if in == (common.Address{}) || out == (common.Address{}) {
		return SwapQuotes{}, errors.New("tokenIn and tokenOut must be CFX or a nonzero 0x-prefixed ERC-20 address")
	}
	if in == out {
		return SwapQuotes{}, errors.New("tokenIn and tokenOut must differ after mapping CFX to WCFX")
	}
	if (req.AmountIn == nil) == (req.AmountOut == nil) {
		return SwapQuotes{}, errors.New("provide exactly one of amountIn or amountOut")
	}
	exactIn := req.AmountIn != nil
	fixed := req.AmountIn
	if !exactIn {
		fixed = req.AmountOut
	}
	if fixed.Sign() <= 0 || fixed.BitLen() > 256 {
		return SwapQuotes{}, errors.New("swap amount must be a positive uint256 integer")
	}
	if s == nil || s.client == nil {
		return SwapQuotes{}, errors.New("Swappi service unavailable")
	}
	block, err := infrarpc.LatestBlock(ctx, s.source, req.ChainID)
	if err != nil {
		return SwapQuotes{}, err
	}
	snapshot, err := s.client.SnapshotAt(ctx, req.ChainID, in, out, block)
	if err != nil {
		return SwapQuotes{}, err
	}
	best, err := bestSwapRoute(snapshot, in, out, fixed, exactIn)
	if err != nil {
		return SwapQuotes{}, err
	}
	if err := s.client.VerifyQuote(ctx, req.ChainID, snapshot.BlockHash, best.path, best.amounts, exactIn); err != nil {
		return SwapQuotes{}, err
	}

	q := SwapQuote{
		ChainID: req.ChainID, DEX: "swappi", TokenIn: req.TokenIn, TokenOut: req.TokenOut,
		QuotedAmount: best.quoted(exactIn).String(),
	}
	if exactIn {
		q.AmountIn = fixed.String()
	} else {
		q.AmountOut = fixed.String()
	}
	route := SwapRoute{AmountIn: best.amounts[0].String(), AmountOut: best.amounts[len(best.amounts)-1].String()}
	for _, a := range best.path {
		route.Path = append(route.Path, a.Hex())
	}
	warnings := swapTokenWarnings(q)
	percent, high := best.priceImpact(q)
	if high != nil {
		warnings = append(warnings, *high)
	}
	route.PriceImpactPercent = percent
	offer := SwapOffer{Quote: q, Routes: []SwapRoute{route}, PriceImpactPercent: percent, QuotedAt: snapshot.Timestamp, Warnings: warnings, BlockNumber: strconv.FormatUint(snapshot.BlockNumber, 10), BlockHash: snapshot.BlockHash.Hex()}
	return SwapQuotes{ChainID: req.ChainID, Quotes: []SwapOffer{offer}}, nil
}

func swapToken(token string, wcfx common.Address) common.Address {
	if token == "CFX" {
		return wcfx
	}
	if !strings.HasPrefix(token, "0x") || !common.IsHexAddress(token) {
		return common.Address{}
	}
	return common.HexToAddress(token)
}

// Equal quotes keep the first path, so enumerate by length, then by address.
func swapPaths(in, out common.Address, candidates []common.Address) [][]common.Address {
	var mids []common.Address
	for _, a := range candidates {
		if a != in && a != out {
			mids = append(mids, a)
		}
	}
	slices.SortFunc(mids, common.Address.Cmp)
	paths := [][]common.Address{{in, out}}
	for _, a := range mids {
		paths = append(paths, []common.Address{in, a, out})
	}
	for _, a := range mids {
		for _, b := range mids {
			if a != b {
				paths = append(paths, []common.Address{in, a, b, out})
			}
		}
	}
	return paths
}

type swapRoute struct {
	path    []common.Address
	amounts []*big.Int
	x, y    *big.Int // Products of input and output reserves in swap order.
}

func (r swapRoute) quoted(exactIn bool) *big.Int {
	if exactIn {
		return r.amounts[len(r.amounts)-1]
	}
	return r.amounts[0]
}

func bestSwapRoute(snapshot swappi.Snapshot, in, out common.Address, fixed *big.Int, exactIn bool) (swapRoute, error) {
	var best swapRoute
	connected := false
	for _, path := range swapPaths(in, out, snapshot.Candidates) {
		route, ok := priceSwapPath(snapshot, path, fixed, exactIn)
		connected = connected || ok
		if route.amounts == nil {
			continue
		}
		if best.amounts == nil {
			best = route
			continue
		}
		cmp := route.quoted(exactIn).Cmp(best.quoted(exactIn))
		if (exactIn && cmp > 0) || (!exactIn && cmp < 0) {
			best = route
		}
	}
	if !connected {
		return swapRoute{}, errors.New("no Swappi route for this token pair on the selected network")
	}
	if best.amounts == nil {
		return swapRoute{}, errors.New("insufficient liquidity for this amount on Swappi")
	}
	return best, nil
}

// Check connectivity independently of price. A present but empty pool is still a link.
func priceSwapPath(snapshot swappi.Snapshot, path []common.Address, fixed *big.Int, exactIn bool) (swapRoute, bool) {
	type reserves struct{ x, y *big.Int }
	hops := make([]reserves, len(path)-1)
	for i := range hops {
		x, y, ok := snapshot.Reserves(path[i], path[i+1])
		if !ok {
			return swapRoute{}, false
		}
		hops[i] = reserves{x, y}
	}
	route := swapRoute{path: path, amounts: make([]*big.Int, len(path)), x: big.NewInt(1), y: big.NewInt(1)}
	index, step, price := 0, 1, swappi.AmountOut
	if !exactIn {
		slices.Reverse(hops)
		index, step, price = len(path)-1, -1, swappi.AmountIn
	}
	route.amounts[index] = fixed
	for _, hop := range hops {
		next, err := price(route.amounts[index], hop.x, hop.y)
		if err != nil {
			return swapRoute{}, true
		}
		index += step
		route.amounts[index] = next
		route.x.Mul(route.x, hop.x)
		route.y.Mul(route.y, hop.y)
	}
	return route, true
}

func swapTokenWarnings(q SwapQuote) []SwapWarning {
	tokens, _ := ListWhitelistedTokens(q.ChainID)
	warnings := []SwapWarning{}
	for _, token := range []string{q.TokenIn, q.TokenOut} {
		if token == "CFX" || slices.ContainsFunc(tokens, func(t Token) bool { return strings.EqualFold(t.Address, token) }) {
			continue
		}
		warnings = append(warnings, SwapWarning{
			Type:    "unlisted_token",
			Message: fmt.Sprintf("%s is outside the token whitelist on chain %d. Verify the contract. Fee-on-transfer and other nonstandard tokens are unsupported.", token, q.ChainID),
		})
	}
	return warnings
}

func (r swapRoute) priceImpact(q SwapQuote) (string, *SwapWarning) {
	in, out := r.amounts[0], r.amounts[len(r.amounts)-1]
	iy := new(big.Int).Mul(in, r.y)
	ox := new(big.Int).Mul(out, r.x)
	loss := new(big.Int).Sub(iy, ox)
	percent := new(big.Int).Mul(loss, big.NewInt(100))
	high := percent.Cmp(new(big.Int).Mul(iy, big.NewInt(15))) > 0
	// Round only for display, after the exact whole-path threshold comparison.
	scaled := percent.Mul(percent, big.NewInt(10000))
	scaled.Add(scaled, new(big.Int).Rsh(iy, 1))
	value := scaled.Quo(scaled, iy).Uint64()
	display := fmt.Sprintf("%d.%04d", value/10000, value%10000)
	if !high {
		return display, nil
	}

	var comparison string
	if q.AmountIn != "" {
		comparison = fmt.Sprintf("For %s, expect to receive %s versus %s at the pre-swap pool rate. The shortfall is %s.",
			q.TokenOut, out, theoreticalUnits(iy, r.x), theoreticalUnits(loss, r.x))
	} else {
		comparison = fmt.Sprintf("For %s, expect to pay %s versus %s at the pre-swap pool rate. The extra payment is %s.",
			q.TokenIn, in, theoreticalUnits(ox, r.y), theoreticalUnits(loss, r.y))
	}
	return display, &SwapWarning{
		Type:    "high_price_impact",
		Message: fmt.Sprintf("The route's exchange rate drops by about %s%% (over 15%%). %s All amounts are in minimum units. The quote includes this difference. A slippage limit only protects against further adverse changes. Try a smaller amount and request a new quote.", display, comparison),
	}
}

// A theoretical amount need not be a whole unit. Never round a real loss to zero.
func theoreticalUnits(numerator, denominator *big.Int) string {
	whole, rem := new(big.Int).QuoRem(numerator, denominator, new(big.Int))
	if rem.Sign() == 0 {
		return whole.String()
	}
	if whole.Sign() == 0 {
		return "less than 1"
	}
	return fmt.Sprintf("between %s and %s", whole, new(big.Int).Add(whole, big.NewInt(1)))
}
