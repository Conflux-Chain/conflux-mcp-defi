package service

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	w "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/v3test"
)

func TestWallFreeXFallback(t *testing.T) {
	for _, tc := range []struct {
		fault string
		fee   uint32
	}{{"", 500}, {"partial", 3000}, {"first", 3000}, {"empty", 0}, {"batch", 0}, {"revert", 0}} {
		r := v3test.New(t, 71, common.HexToHash("0x5"), nil)
		r.Fault = tc.fault
		c := w.NewClient(r, nil, "")
		if err := c.Verify(t.Context(), 71); err != nil {
			t.Fatal(err)
		}
		req := w.Request{ChainID: 71, In: r.In, Out: r.Out, ExactIn: true, Fixed: big.NewInt(1000)}
		routes, warnings, err := quoteWallFreeX(t.Context(), c, req, infrarpc.Block{Hash: r.Hash}, nil, errors.New("rate limited"))
		if tc.fee == 0 {
			if err == nil || len(routes) != 0 || strings.Contains(err.Error(), "sensitive") {
				t.Fatal(tc, err)
			}
			continue
		}
		if err != nil || len(routes) != 1 || routes[0].Hops[0].Fee != tc.fee || len(warnings) != 1 || !strings.Contains(warnings[0].Message, "rate limited") {
			t.Fatal(tc, routes, warnings, err)
		}
	}
}

func TestWallFreeXComparison(t *testing.T) {
	for _, exactIn := range []bool{true, false} {
		r := newQuoteRPC(t, 71)
		vr := v3test.New(t, 71, common.HexToHash("0x37"), r)
		r.pool(vr.In, vr.Out, 1000, 2000)
		r.amounts = []int64{1000, 998}
		req := SwapQuoteRequest{ChainID: 71, DEX: "all", TokenIn: "CFX", TokenOut: vr.Out.Hex(), AmountIn: big.NewInt(1000)}
		if !exactIn {
			req.AmountIn = nil
			req.AmountOut = big.NewInt(1000)
			r.pool(vr.In, vr.Out, 1001, 2000)
			r.amounts = []int64{1004, 1000}
		}
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { hits.Add(1); fmt.Fprint(w, vr.Candidate(true)) }))
		defer srv.Close()
		s := r.service(t)
		s.wall = w.NewClient(vr, nil, srv.URL)
		s.source = vr
		if err := s.wall.Verify(t.Context(), 71); err != nil {
			t.Fatal(err)
		}
		vr.Headers = 0
		list, err := s.QuoteSwap(t.Context(), req)
		if err != nil || len(list.Quotes) != 2 || hits.Load() != 1 || vr.Headers != 1 {
			t.Fatal(list, err, hits.Load(), vr.Headers)
		}
		first, second := list.Quotes[0], list.Quotes[1]
		if first.BlockHash != second.BlockHash || first.BlockHash != vr.Hash.Hex() || first.BlockNumber != "55" || first.Quote.DEX != map[bool]string{true: "swappi", false: "wallfreex"}[exactIn] {
			t.Fatal(list)
		}
		for _, item := range list.Quotes {
			if item.Quote.DEX == "wallfreex" && (len(item.Routes) != 2 || item.Quote.QuotedAmount != map[bool]string{true: "997", false: "1003"}[exactIn]) {
				t.Fatal(item)
			}
		}
		req.DEX = "swappi"
		if _, err := s.QuoteSwap(t.Context(), req); err != nil || hits.Load() != 1 {
			t.Fatal(hits.Load(), err)
		}
		req.DEX = "all"
		r.fault = "timeout"
		ctx, cancel := context.WithTimeout(t.Context(), 600*time.Millisecond)
		other, err := s.QuoteSwap(ctx, req)
		cancel()
		if err != nil || len(other.Quotes) != 1 || other.Quotes[0].Quote.DEX != "wallfreex" || len(other.Failures) != 1 || other.Failures[0].DEX != "swappi" || !strings.Contains(other.Failures[0].Reason, "timed out") {
			t.Fatal(other, err)
		}
		r.fault = "orphan"
		vr.Fault = "batch"
		if invalid, err := s.QuoteSwap(t.Context(), req); err == nil || len(invalid.Quotes) > 0 {
			t.Fatal("retained orphaned offer", invalid)
		}
		r.fault = ""
		partial, err := s.QuoteSwap(t.Context(), req)
		if err != nil || len(partial.Quotes) != 1 || len(partial.Failures) != 1 || partial.Failures[0].DEX != "wallfreex" || strings.Contains(partial.Failures[0].Reason, "sensitive") {
			t.Fatal(partial, err)
		}
		r.fault = "rpc"
		if _, err := s.QuoteSwap(t.Context(), req); err == nil || !strings.Contains(err.Error(), "wallfreex") || !strings.Contains(err.Error(), "swappi") {
			t.Fatal(err)
		}
	}
}

func TestWallFreeXMultiHopFallback(t *testing.T) {
	for _, exactIn := range []bool{true, false} {
		r := v3test.New(t, 71, common.HexToHash("0x5"), nil)
		c := w.NewClient(r, nil, "")
		if err := c.Verify(t.Context(), 71); err != nil {
			t.Fatal(err)
		}
		req := w.Request{ChainID: 71, In: r.In, Out: r.Out, ExactIn: exactIn, Fixed: big.NewInt(1000)}
		for _, fault := range []string{"multihop", "partial-hop"} {
			if !exactIn && fault == "partial-hop" {
				continue
			}
			r.Fault = fault
			routes, err := localWallFreeX(t.Context(), c, req, infrarpc.Block{Hash: r.Hash})
			if err != nil || len(routes) != 1 {
				t.Fatal(err, routes)
			}
			route := routes[0]
			if exactIn && fault == "partial-hop" {
				if len(route.Hops) != 1 || route.AmountOut.Int64() != 990 {
					t.Fatal(route)
				}
			} else if len(route.Hops) != 3 || route.Hops[1].Fee != 10000 || exactIn && route.AmountOut.Int64() != 997 || !exactIn && route.AmountIn.Int64() != 1003 {
				t.Fatal(route)
			}
		}
	}
}

func TestWallFreeXUnlistedIntermediate(t *testing.T) {
	d, _ := w.DeploymentFor(71)
	mid := "0x1111111111111111111111111111111111111111"
	q := SwapQuote{ChainID: 71, TokenIn: "CFX", TokenOut: d.Candidates[3].Hex()}
	warnings := swapTokenWarnings(q, mid, mid)
	if len(warnings) != 1 || !strings.Contains(warnings[0].Message, mid) {
		t.Fatal(warnings)
	}
}
func TestWallFreeXFallbackOnCyclicSplit(t *testing.T) {
	r := v3test.New(t, 71, common.HexToHash("0x05"), nil)
	c := w.NewClient(r, nil, "")
	if err := c.Verify(t.Context(), 71); err != nil {
		t.Fatal(err)
	}
	req := w.Request{ChainID: 71, In: r.In, Out: r.Out, ExactIn: true, Fixed: big.NewInt(1000)}
	mid := r.D.Candidates[1]
	hop := func(a, b common.Address, addr string, fee uint32) w.Hop {
		return w.Hop{In: a, Out: b, Pool: common.HexToAddress(addr), Fee: fee}
	}
	parts := []w.Allocation{
		{Fixed: big.NewInt(650), Hops: []w.Hop{hop(r.In, mid, "0x19", 500), hop(mid, r.In, "0x20", 3000), hop(r.In, r.Out, "0x11", 500)}},
		{Fixed: big.NewInt(350), Hops: []w.Hop{hop(r.In, r.Out, "0x12", 3000)}},
	}
	routes, warnings, err := quoteWallFreeX(t.Context(), c, req, infrarpc.Block{Hash: r.Hash}, parts, nil)
	if err != nil || len(routes) != 1 || len(routes[0].Hops) != 1 || routes[0].AmountIn.Int64() != 1000 || len(warnings) != 1 || warnings[0].Type != "route_fallback" {
		t.Fatal(routes, warnings, err)
	}
}
