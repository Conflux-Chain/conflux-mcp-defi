package swappi

import (
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

func TestPairKey(t *testing.T) {
	f := common.HexToAddress("0x01")
	a, b := common.HexToAddress("0x02"), common.HexToAddress("0x03")
	k := pairKey(71, f, a, b)
	if k != pairKey(71, f, b, a) || k == pairKey(1030, f, a, b) || k == pairKey(71, a, a, b) {
		t.Fatal("pair order, chain or factory mismatch")
	}
}

func warm(t *testing.T, id int) (*Client, *rpcFixture) {
	t.Helper()
	r := &rpcFixture{}
	c := NewClient(r)
	if err := c.Refresh(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	r.requests = nil
	return c, r
}

func TestSwappiSnapshot(t *testing.T) {
	for _, tc := range []struct {
		id, candidates, pairs int
		missing, reserves     string
	}{
		{71, 4, 15, "pairs:9", "reserves:15"}, {1030, 7, 36, "pairs:15", "reserves:36"},
	} {
		c, r := warm(t, tc.id)
		r.block = 5
		s, err := c.Snapshot(t.Context(), tc.id, testIn, testOut)
		if err != nil {
			t.Fatal(err)
		}
		r.check(t, "eth_getBlockByNumber", tc.missing, tc.reserves)
		if s.BlockNumber != 5 || s.BlockHash != common.HexToHash("0x06") || s.Timestamp != 0x1234 || len(s.Candidates) != tc.candidates || len(s.Pairs) != tc.pairs {
			t.Fatalf("wrong snapshot %+v", s)
		}
		x, y, ok := s.Reserves(testIn, testOut)
		if !ok || x.Int64() != 20 || y.Int64() != 15 {
			t.Fatalf("reversed reserves %v %v %v", x, y, ok)
		}
		for _, p := range s.Pairs {
			if p.Token0.Cmp(p.Token1) >= 0 || p.Address != fixtureAddress(tc.id, p.Token0, p.Token1) {
				t.Fatalf("wrong pool %+v", p)
			}
		}
		r.block++
		next, err := c.Snapshot(t.Context(), tc.id, testOut, testIn)
		if err != nil {
			t.Fatal(err)
		}
		r.check(t, "eth_getBlockByNumber", tc.reserves)
		a, b, ok := next.Reserves(testOut, testIn)
		if !ok || a.Int64() != 16 || b.Int64() != 20 || y.Int64() != 15 {
			t.Fatalf("stale or shared reserves %v %v %v", a, b, y)
		}
	}
}

func TestSwappiAbsentAndEmptyPairs(t *testing.T) {
	c, r := warm(t, 71)
	r.fault = "missing direct"
	s, err := c.Snapshot(t.Context(), 71, testIn, testOut)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.Reserves(testIn, testOut); ok {
		t.Fatal("absent pair returned")
	}
	r.check(t, "eth_getBlockByNumber", "pairs:9", "reserves:14")
	r.block++
	r.fault = "empty"
	s, err = c.Snapshot(t.Context(), 71, testIn, testOut)
	if err != nil {
		t.Fatal(err)
	}
	r.check(t, "eth_getBlockByNumber", "pairs:1", "reserves:15")
	x, y, ok := s.Reserves(testIn, testOut)
	if !ok || x.Sign() != 0 || y.Sign() != 0 {
		t.Fatal("lost empty pool")
	}
}

func TestSwappiFailedWarmupAllowsOnDemandRead(t *testing.T) {
	r := &rpcFixture{fault: "failed"}
	c := NewClient(r)
	if err := c.Refresh(t.Context(), 71); err == nil {
		t.Fatal("ignored failed warmup")
	}
	r.requests = nil
	r.fault = "absent"
	s, err := c.Snapshot(t.Context(), 71, testIn, testOut)
	if err != nil || len(s.Pairs) != 0 {
		t.Fatalf("expected no pools: %v %v", s, err)
	}
	r.check(t, "eth_getBlockByNumber", "pairs:15")
}

func TestSwappiRecheckCachedPairAfterReorg(t *testing.T) {
	c, r := warm(t, 71)
	first, err := c.Snapshot(t.Context(), 71, testIn, testOut)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok := first.Reserves(testIn, testOut); !ok {
		t.Fatal("missing initial direct pool")
	}
	r.check(t, "eth_getBlockByNumber", "pairs:9", "reserves:15")

	r.block++
	r.fault = "missing direct"
	if _, err := c.Snapshot(t.Context(), 71, testIn, testOut); err == nil {
		t.Fatal("accepted empty return data from orphaned contract")
	}
	r.check(t, "eth_getBlockByNumber", "reserves:15")

	r.block++
	next, err := c.Snapshot(t.Context(), 71, testOut, testIn)
	if err != nil {
		t.Fatal(err)
	}
	r.check(t, "eth_getBlockByNumber", "pairs:1", "reserves:14")
	if _, _, ok := next.Reserves(testIn, testOut); ok || len(next.Pairs) != 14 {
		t.Fatal("expected all other pools and no direct pool")
	}
}

func TestSwappiFailedRefreshPreservesCache(t *testing.T) {
	c, r := warm(t, 71)
	r.fault = "truncated"
	if err := c.Refresh(t.Context(), 71); err == nil {
		t.Fatal("ignored failed refresh")
	}
	r.requests = nil
	r.fault = ""
	d, _ := DeploymentFor(71)
	if _, err := c.Snapshot(t.Context(), 71, d.Candidates[0], d.Candidates[1]); err != nil {
		t.Fatal(err)
	}
	r.check(t, "eth_getBlockByNumber", "reserves:6")
}

func TestSwappiBatchFailure(t *testing.T) {
	for _, fault := range []string{"reorg", "truncated", "short", "padding", "failed", "missing", "alias"} {
		t.Run(fault, func(t *testing.T) {
			c, r := warm(t, 71)
			r.fault = fault
			if _, err := c.Snapshot(t.Context(), 71, testIn, testOut); err == nil {
				t.Fatal("accepted invalid getPair batch")
			}
			r.check(t, "eth_getBlockByNumber", "pairs:9")
			d, _ := DeploymentFor(71)
			if _, err := c.Snapshot(t.Context(), 71, d.Candidates[0], d.Candidates[1]); err == nil {
				t.Fatal("accepted invalid reserves batch")
			}
			r.check(t, "eth_getBlockByNumber", "reserves:6")
			r.fault = ""
			if _, err := c.Snapshot(t.Context(), 71, testIn, testOut); err != nil {
				t.Fatal(err)
			}
			missing := "pairs:9"
			if fault == "short" || fault == "padding" || fault == "failed" {
				missing = "pairs:10" // Recheck the pool with the invalid result too.
			}
			r.check(t, "eth_getBlockByNumber", missing, "reserves:15")
		})
	}
}

func TestSwappiInvalidRead(t *testing.T) {
	c, r := warm(t, 71)
	for _, out := range []common.Address{{}, testIn} {
		if _, err := c.Snapshot(t.Context(), 71, testIn, out); err == nil {
			t.Fatal("accepted invalid endpoints")
		}
	}
	r.check(t)
	r.fault = "header"
	if _, err := c.Snapshot(t.Context(), 71, testIn, testOut); err == nil {
		t.Fatal("accepted incomplete header")
	}
	r.check(t, "eth_getBlockByNumber")
}

func TestSwappiUnverifiedPairsDoNotEnterCache(t *testing.T) {
	for _, fault := range []string{"reorg during reserves", "duplicate address"} {
		t.Run(fault, func(t *testing.T) {
			c, r := warm(t, 71)
			r.fault = fault
			if _, err := c.Snapshot(t.Context(), 71, testIn, testOut); err == nil {
				t.Fatal("unexpected successful quote")
			}
			if fault == "duplicate address" {
				r.check(t, "eth_getBlockByNumber", "pairs:9")
			} else {
				r.check(t, "eth_getBlockByNumber", "pairs:9", "reserves:15")
			}
			r.block++
			r.fault = ""
			if _, err := c.Snapshot(t.Context(), 71, testIn, testOut); err != nil {
				t.Fatal(err)
			}
			r.check(t, "eth_getBlockByNumber", "pairs:9", "reserves:15")
		})
	}
}

func TestSwappiConcurrentRefresh(t *testing.T) {
	c, r := warm(t, 71)
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			if i%2 == 0 {
				if err := c.Refresh(t.Context(), 71); err != nil {
					t.Error(err)
				}
			} else if _, err := c.Snapshot(t.Context(), 71, testIn, testOut); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	r.requests = nil
	if _, err := c.Snapshot(t.Context(), 71, testIn, testOut); err != nil {
		t.Fatal(err)
	}
	r.check(t, "eth_getBlockByNumber", "reserves:15")
}

func TestSnapshotAtReusesBlock(t *testing.T) {
	c, r := warm(t, 71)
	r.block = 16
	b := infrarpc.Block{Number: 16, Timestamp: 0x1234, Hash: common.HexToHash("0x11")}
	got, err := c.SnapshotAt(t.Context(), 71, testIn, testOut, b)
	if err != nil || got.BlockHash != b.Hash || got.BlockNumber != 16 || got.Timestamp != b.Timestamp {
		t.Fatal(got, err)
	}
	r.check(t, "pairs:9", "reserves:15")
	r.block++
	if _, err := c.SnapshotAt(t.Context(), 71, testIn, testOut, b); err == nil {
		t.Fatal("accepted orphaned block")
	}
}
