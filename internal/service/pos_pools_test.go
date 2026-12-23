package service

import (
	"math/big"
	"testing"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
)

func TestPoSListWithoutRates(t *testing.T) {
	s := NewPoSService(nil, nil)
	for id, want := range map[int]int{1030: 5, 71: 2} {
		got, err := s.ListPoSPools(t.Context(), id)
		if err != nil || len(got.Pools) != want || got.ChainID != id {
			t.Fatal(got, err)
		}
		for _, p := range got.Pools {
			if p.ServiceFeePercent != nil || p.AnnualizedRate.Percent != nil || p.AnnualizedRate.Kind != "unknown" {
				t.Fatal(p)
			}
			if p.Type == "standard" {
				if !p.SupportsPositions || len(p.SupportedActions) != 4 || p.ReceiptToken != nil {
					t.Fatal(p)
				}
			} else if p.SupportsPositions || len(p.SupportedActions) != 0 || p.ReceiptToken == nil {
				t.Fatal(p)
			}
		}
	}
	if _, err := s.ListPoSPools(t.Context(), 1029); err == nil {
		t.Fatal("Core cannot be selected")
	}
}

func TestPoSFees(t *testing.T) {
	pools, _ := pospool.Pools(1030)
	es := pospool.Rate{Annual: big.NewInt(734), Share: big.NewInt(10000)}
	a, fee := posPoolRate(pools[1], es, pospool.CoreRate{Share: big.NewInt(9200), BridgeShare: big.NewInt(1000000000)})
	if a.Percent == nil || *a.Percent != "7.34" || a.Kind != "apr" || fee == nil || *fee != "8" {
		t.Fatal(a, fee)
	}
	_, fee = posPoolRate(pools[0], es, pospool.CoreRate{Share: big.NewInt(9200)})
	if fee != nil {
		t.Fatal("unverified bridge")
	}
	a, fee = posPoolRate(pools[2], pospool.Rate{}, pospool.CoreRate{Share: big.NewInt(10000), BridgeShare: big.NewInt(900000000), Hourly: big.NewInt(11389)})
	if fee == nil || *fee != "10" || a.Percent == nil || *a.Percent != "10.49" || a.FeeBasis != "gross" || a.Kind != "apy" {
		t.Fatal(a, fee)
	}
}
