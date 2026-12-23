package service

import (
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
)

func TestQuoteSwapOneUnit(t *testing.T) {
	const a, b = "10000000000000000000", "9999999999999999999"
	offers := []SwapOffer{{Quote: SwapQuote{QuotedAmount: b}}, {Quote: SwapQuote{QuotedAmount: a}}}
	offers = append(offers, SwapOffer{Quote: SwapQuote{DEX: "swappi", QuotedAmount: a}})
	sortOffers(offers, true)
	if len(offers) != 3 || offers[1].Quote.DEX != "swappi" || offers[1].Quote.QuotedAmount != a {
		t.Fatal(offers)
	}
	if offers[0].Quote.QuotedAmount != a {
		t.Fatal(offers)
	}
	sortOffers(offers, false)
	if offers[0].Quote.QuotedAmount != b {
		t.Fatal(offers)
	}
}

func TestSwapImpactBoundary(t *testing.T) {
	for _, exactIn := range []bool{true, false} {
		for _, tc := range []struct {
			a, b       int64
			high, legs int
		}{{850000, 850000, 0, 0}, {849999, 850001, 0, 1}, {849999, 850000, 1, 1}, {845000, 830000, 1, 2}} {
			var routes []wallfreex.Route
			for _, out := range []int64{tc.a, tc.b} {
				routes = append(routes, wallfreex.Route{Hops: []wallfreex.Hop{{In: common.HexToAddress("0x1"), Out: common.HexToAddress("0x2"), Fee: 500}}, AmountIn: big.NewInt(1000000), AmountOut: big.NewInt(out), SqrtPricesX96: []*big.Int{new(big.Int).Lsh(big.NewInt(1), 96)}})
			}
			q := SwapQuote{TokenIn: "CFX", TokenOut: "T"}
			if exactIn {
				q.AmountIn = "2000000"
			} else {
				q.AmountOut = big.NewInt(tc.a + tc.b).String()
			}
			offer := SwapOffer{Quote: q}
			if err := applyWallRoutes(&offer, routes); err != nil {
				t.Fatal(err)
			}
			high, legs := 0, 0
			for _, w := range offer.Warnings {
				switch w.Type {
				case "high_price_impact":
					high++
				case "high_route_price_impact":
					legs++
					if !strings.Contains(w.Message, "50.0000%") {
						t.Fatal(w)
					}
				}
			}
			if high != tc.high || legs != tc.legs {
				t.Fatal(tc, offer)
			}
		}
	}
}

func TestSwapImpactDirection(t *testing.T) {
	a, b := common.HexToAddress("0x01"), common.HexToAddress("0x02")
	for _, tc := range []struct {
		in, out common.Address
		want    string
	}{{a, b, "4"}, {b, a, "1/4"}} {
		got := poolRate(wallfreex.Route{Hops: []wallfreex.Hop{{In: tc.in, Out: tc.out}}, SqrtPricesX96: []*big.Int{new(big.Int).Lsh(big.NewInt(1), 97)}})
		if got.RatString() != tc.want {
			t.Fatal(got)
		}
	}
}
