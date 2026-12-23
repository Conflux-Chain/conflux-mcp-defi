package service

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
)

// Keep theoretical amounts fractional until after summing across split routes.
type swapImpact struct {
	in, out             *big.Int
	theoryIn, theoryOut *big.Rat
}

func newImpact(in, out *big.Int, rate *big.Rat) swapImpact {
	return swapImpact{in, out, new(big.Rat).Quo(new(big.Rat).SetInt(out), rate), new(big.Rat).Mul(new(big.Rat).SetInt(in), rate)}
}

func poolRate(r wallfreex.Route) *big.Rat {
	rate := big.NewRat(1, 1)
	scale := new(big.Int).Lsh(big.NewInt(1), 192)
	for i, h := range r.Hops {
		sqrt := r.SqrtPricesX96[i]
		hop := new(big.Rat).SetFrac(new(big.Int).Mul(sqrt, sqrt), scale)
		if h.In.Cmp(h.Out) > 0 {
			hop.Inv(hop)
		}
		rate.Mul(rate, hop)
	}
	return rate
}

func (v swapImpact) percent() (string, bool) {
	ratio := new(big.Rat).Quo(new(big.Rat).SetInt(v.out), v.theoryOut)
	loss := new(big.Rat).Sub(big.NewRat(1, 1), ratio)
	pct := loss.Mul(loss, big.NewRat(100, 1))
	return pct.FloatString(4), pct.Cmp(big.NewRat(15, 1)) > 0
}

func (v swapImpact) apply(offer *SwapOffer) {
	display, high := v.percent()
	offer.PriceImpactPercent = display
	if !high {
		return
	}
	units := func(r *big.Rat) string { return theoreticalUnits(r.Num(), r.Denom()) }
	var comparison string
	if offer.Quote.AmountIn != "" {
		diff := new(big.Rat).Sub(v.theoryOut, new(big.Rat).SetInt(v.out))
		comparison = fmt.Sprintf("For %s, expect to receive %s versus %s at the pre-swap pool rate. The shortfall is %s.", offer.Quote.TokenOut, v.out, units(v.theoryOut), units(diff))
	} else {
		diff := new(big.Rat).Sub(new(big.Rat).SetInt(v.in), v.theoryIn)
		comparison = fmt.Sprintf("For %s, expect to pay %s versus %s at the pre-swap pool rate. The extra payment is %s.", offer.Quote.TokenIn, v.in, units(v.theoryIn), units(diff))
	}
	offer.Warnings = append(offer.Warnings, SwapWarning{Type: "high_price_impact", Message: fmt.Sprintf("The swap's exchange rate drops by about %s%% (over 15%%). %s All amounts are in minimum units. The quote includes this difference. A slippage limit only protects against further adverse changes. Try a smaller amount and request a new quote.", display, comparison)})
}

func applyWallRoutes(offer *SwapOffer, routes []wallfreex.Route) error {
	total := swapImpact{new(big.Int), new(big.Int), new(big.Rat), new(big.Rat)}
	for _, r := range routes {
		total.in.Add(total.in, r.AmountIn)
		total.out.Add(total.out, r.AmountOut)
	}
	if total.in.Sign() <= 0 || total.out.Sign() <= 0 || total.in.BitLen() > 256 || total.out.BitLen() > 256 {
		return errors.New("invalid WallFreeX total amount")
	}
	if offer.Quote.AmountIn != "" {
		offer.Quote.QuotedAmount = total.out.String()
	} else {
		offer.Quote.QuotedAmount = total.in.String()
	}
	for i, r := range routes {
		impact := newImpact(r.AmountIn, r.AmountOut, poolRate(r))
		total.theoryIn.Add(total.theoryIn, impact.theoryIn)
		total.theoryOut.Add(total.theoryOut, impact.theoryOut)
		display, high := impact.percent()
		route := SwapRoute{Path: []string{r.Hops[0].In.Hex()}, AmountIn: r.AmountIn.String(), AmountOut: r.AmountOut.String(), PriceImpactPercent: display}
		for _, h := range r.Hops {
			route.Path = append(route.Path, h.Out.Hex())
			route.Pools = append(route.Pools, h.Pool.Hex())
			route.Fees = append(route.Fees, h.Fee)
		}
		offer.Routes = append(offer.Routes, route)
		if high && len(routes) > 1 {
			share := new(big.Rat).SetFrac(new(big.Int).Mul(r.AmountIn, big.NewInt(100)), total.in)
			offer.Warnings = append(offer.Warnings, SwapWarning{Type: "high_route_price_impact", Message: fmt.Sprintf("Route %d uses %s%% of the input with %s%% price impact (over 15%%).", i+1, share.FloatString(4), display)})
		}
	}
	total.apply(offer)
	return nil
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
