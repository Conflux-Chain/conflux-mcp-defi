package service

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethrpc "github.com/ethereum/go-ethereum/rpc"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
)

type SwapService struct {
	wall   *wallfreex.Client
	client *swappi.Client
	source infrarpc.Caller
}

func NewSwapService(client *swappi.Client, wall *wallfreex.Client, source infrarpc.Caller) *SwapService {
	return &SwapService{wall: wall, client: client, source: source}
}

type SwapQuoteRequest struct {
	ChainID             int
	TokenIn, TokenOut   string
	AmountIn, AmountOut *big.Int
	DEX                 string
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

	if s == nil || s.source == nil {
		return SwapQuotes{}, errors.New("swap service unavailable")
	}
	dexes := []string{req.DEX}
	switch req.DEX {
	case "":
		dexes[0] = "swappi"
	case "all":
		dexes = []string{"swappi", "wallfreex"}
	case "wallfreex", "swappi":
	default:
		return SwapQuotes{}, errors.New("dex must be swappi, wallfreex or all")
	}
	trade := wallfreex.Request{ChainID: req.ChainID, In: in, Out: out, Fixed: fixed, ExactIn: exactIn}
	var parts []wallfreex.Allocation
	var routingErr error
	if slices.Contains(dexes, "wallfreex") {
		parts, routingErr = s.wall.Candidates(ctx, trade)
	}
	if err := ctx.Err(); err != nil {
		return SwapQuotes{}, err
	}
	block, err := infrarpc.LatestBlock(ctx, s.source, req.ChainID)
	if err != nil {
		return SwapQuotes{}, fmt.Errorf("%s: %w", strings.Join(dexes, ", "), err)
	}
	// Bound the two independent reads without renewing the request deadline.
	type outcome struct {
		offer SwapOffer
		err   error
	}
	results := make([]outcome, len(dexes))
	run := func(ctx context.Context, i int) {
		dex := dexes[i]
		q := SwapQuote{ChainID: req.ChainID, DEX: dex, TokenIn: req.TokenIn, TokenOut: req.TokenOut}
		if exactIn {
			q.AmountIn = fixed.String()
		} else {
			q.AmountOut = fixed.String()
		}
		offer := SwapOffer{Quote: q, QuotedAt: block.Timestamp, BlockNumber: strconv.FormatUint(block.Number, 10), BlockHash: block.Hash.Hex(), Warnings: []SwapWarning{}}
		var failure error
		if dex == "swappi" {
			failure = s.swappiOffer(ctx, block, trade, &offer)
		} else {
			routes, warnings, e := quoteWallFreeX(ctx, s.wall, trade, block, parts, routingErr)
			failure = e
			if e == nil {
				offer.Warnings = append(offer.Warnings, warnings...)
				failure = applyWallRoutes(&offer, routes)
			}
		}

		if ctx.Err() == context.DeadlineExceeded {
			failure = errors.New("on-chain quote timed out")
		}
		if failure == nil {
			var mids []string
			if dex == "wallfreex" {
				for _, route := range offer.Routes {
					mids = append(mids, route.Path[1:len(route.Path)-1]...)
				}
			}
			offer.Warnings = append(swapTokenWarnings(q, mids...), offer.Warnings...)
		}
		results[i] = outcome{offer, failure}
	}
	if len(dexes) == 1 {
		run(ctx, 0)
	} else {
		budget := 15 * time.Second
		if deadline, ok := ctx.Deadline(); ok {
			remaining := time.Until(deadline)
			budget = min(budget, remaining-remaining/5)
		}
		var group sync.WaitGroup
		for i := range dexes {
			group.Go(func() {
				child, cancel := context.WithTimeout(ctx, budget)
				defer cancel()
				run(child, i)
			})
		}
		group.Wait()
	}
	if err := ctx.Err(); err != nil {
		return SwapQuotes{}, err
	}
	list := SwapQuotes{ChainID: req.ChainID}
	for i, result := range results {
		if result.err != nil {
			list.Failures = append(list.Failures, SwapFailure{DEX: dexes[i], Reason: result.err.Error()})
			continue
		}
		list.Quotes = append(list.Quotes, result.offer)
	}
	if len(list.Quotes) == 0 {
		var messages []string
		for _, f := range list.Failures {
			messages = append(messages, f.DEX+": "+f.Reason)
		}
		return SwapQuotes{}, errors.New(strings.Join(messages, ". "))
	}
	// A second platform may have failed because the common block was orphaned.
	// Recheck canonicality before exposing the surviving offer.
	if len(list.Failures) > 0 {
		var code hexutil.Bytes
		if err := s.source.Call(ctx, req.ChainID, "eth_getCode", &code, d.Multicall3.Hex(), ethrpc.BlockNumberOrHashWithHash(block.Hash, true)); err != nil || len(code) == 0 {
			return SwapQuotes{}, errors.New("swappi, wallfreex: cannot verify canonical quote block")
		}
	}
	sortOffers(list.Quotes, exactIn)
	return list, nil
}

func sortOffers(offers []SwapOffer, exactIn bool) {
	slices.SortStableFunc(offers, func(a, b SwapOffer) int {
		cmp := swapAmount(a.Quote.QuotedAmount).Cmp(swapAmount(b.Quote.QuotedAmount))
		if exactIn {
			return -cmp
		}
		return cmp
	})
}

func (s *SwapService) swappiOffer(ctx context.Context, block infrarpc.Block, trade wallfreex.Request, offer *SwapOffer) error {
	if s.client == nil {
		return errors.New("Swappi service unavailable")
	}
	snapshot, err := s.client.SnapshotAt(ctx, trade.ChainID, trade.In, trade.Out, block)
	if err != nil {
		return err
	}
	best, err := bestSwapRoute(snapshot, trade.In, trade.Out, trade.Fixed, trade.ExactIn)
	if err != nil {
		return err
	}
	if err := s.client.VerifyQuote(ctx, trade.ChainID, block.Hash, best.path, best.amounts, trade.ExactIn); err != nil {
		return err
	}
	offer.Quote.QuotedAmount = best.quoted(trade.ExactIn).String()
	in, out := best.amounts[0], best.amounts[len(best.amounts)-1]
	impact := newImpact(in, out, new(big.Rat).SetFrac(best.y, best.x))
	impact.apply(offer)
	route := SwapRoute{AmountIn: in.String(), AmountOut: out.String(), PriceImpactPercent: offer.PriceImpactPercent}
	for _, a := range best.path {
		route.Path = append(route.Path, a.Hex())
	}
	offer.Routes = []SwapRoute{route}
	return nil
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

func swapTokenWarnings(q SwapQuote, mids ...string) []SwapWarning {
	tokens, _ := ListWhitelistedTokens(q.ChainID)
	warnings := []SwapWarning{}
	seen := map[string]bool{}
	for _, token := range append([]string{q.TokenIn, q.TokenOut}, mids...) {
		key := strings.ToLower(token)
		if seen[key] {
			continue
		}
		seen[key] = true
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
