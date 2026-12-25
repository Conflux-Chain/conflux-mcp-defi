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

func TestPHXV2APY(t *testing.T) {
	pools, _ := pospool.Pools(1030)
	for _, tc := range []struct {
		hourly int64
		want   string
	}{
		{1, "0"}, {5, "0"}, {6, "0.01"}, // either side of 0.005%
		{114, "0.1"}, {1130, "0.99"}, {1131, "1"},
		{8482, "7.71"}, {9449, "8.63"}, {10333, "9.47"}, {11389, "10.49"},
	} {
		rate, _ := posPoolRate(pools[2], pospool.Rate{}, pospool.CoreRate{Hourly: big.NewInt(tc.hourly)})
		if rate.Percent == nil || rate.Kind != "apy" || rate.FeeBasis != "gross" {
			t.Fatalf("hourly %d: unexpected APY metadata %+v", tc.hourly, rate)
		}
		if *rate.Percent != tc.want {
			t.Errorf("hourly %d: got %s, want %s", tc.hourly, *rate.Percent, tc.want)
		}
	}
}

func TestPHXV2HourlyBounds(t *testing.T) {
	pools, _ := pospool.Pools(1030)
	for _, hourly := range []*big.Int{nil, big.NewInt(-1), big.NewInt(0), big.NewInt(1_000_000_000), big.NewInt(1_000_000_001)} {
		core := pospool.CoreRate{Hourly: hourly, Share: big.NewInt(10000), BridgeShare: big.NewInt(900000000)}
		rate, fee := posPoolRate(pools[2], pospool.Rate{}, core)
		if rate != (AnnualizedRate{Kind: "unknown", FeeBasis: "unknown"}) || fee == nil || *fee != "10" {
			t.Errorf("hourly %v: expected unknown APY and independent fee", hourly)
		}
	}
	// Compare the largest valid input with the original exact rational calculation.
	hours := big.NewInt(8760)
	num := new(big.Int).Exp(big.NewInt(1_999_999_999), hours, nil)
	den := new(big.Int).Exp(big.NewInt(1_000_000_000), hours, nil)
	num.Sub(num, den).Mul(num, big.NewInt(100))
	want := formatRat(new(big.Rat).SetFrac(num, den), 2)
	rate, _ := posPoolRate(pools[2], pospool.Rate{}, pospool.CoreRate{Hourly: big.NewInt(999_999_999)})
	if rate.Percent == nil || *rate.Percent != want {
		t.Error("APY at upper bound differs from exact rational result")
	}
}

func BenchmarkPHXV2Rate(b *testing.B) {
	pools, _ := pospool.Pools(1030)
	core := pospool.CoreRate{Hourly: big.NewInt(11389), Share: big.NewInt(10000), BridgeShare: big.NewInt(900000000)}
	for b.Loop() {
		posPoolRate(pools[2], pospool.Rate{}, core)
	}
}
