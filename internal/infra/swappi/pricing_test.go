package swappi

import (
	"math/big"
	"testing"
)

func TestSwappiRoundTrip(t *testing.T) {
	x, y := big.NewInt(1000), big.NewInt(2000)
	out, err := AmountOut(big.NewInt(100), x, y)
	if err != nil || out.String() != "181" {
		t.Fatalf("out=%v err=%v", out, err)
	}
	in, err := AmountIn(out, x, y)
	if err != nil || in.String() != "100" {
		t.Fatalf("in=%v err=%v", in, err)
	}
	if x.Int64() != 1000 || y.Int64() != 2000 || out.Int64() != 181 {
		t.Fatal("mutated shared reserves or amount")
	}
}

func TestSwappiFeeAndRounding(t *testing.T) {
	// A 25 bps fee gives 1814, whereas 30 bps gives 1813.
	got, err := AmountOut(big.NewInt(1000), big.NewInt(10000), big.NewInt(20000))
	if err != nil || got.Int64() != 1814 {
		t.Fatalf("out=%v err=%v", got, err)
	}
	// 399 * 1 * 10000 / ((2 - 1) * 9975) divides exactly. Router still adds one.
	got, err = AmountIn(big.NewInt(1), big.NewInt(399), big.NewInt(2))
	if err != nil || got.Int64() != 401 {
		t.Fatalf("in=%v err=%v", got, err)
	}
}

func TestSwappiAmountBounds(t *testing.T) {
	one, two := big.NewInt(1), big.NewInt(2)
	maximum := new(big.Int).Sub(new(big.Int).Lsh(one, 256), one)
	for _, amount := range []*big.Int{nil, big.NewInt(-1), new(big.Int), maximum, new(big.Int).Add(maximum, one)} {
		if _, err := AmountOut(amount, one, two); err == nil {
			t.Errorf("accepted input %v", amount)
		}
		if _, err := AmountIn(amount, one, two); err == nil {
			t.Errorf("accepted output %v", amount)
		}
	}
	for _, invalid := range []*big.Int{nil, new(big.Int), big.NewInt(-1), new(big.Int).Lsh(one, 112)} {
		if _, err := AmountOut(one, invalid, two); err == nil {
			t.Errorf("accepted reserve %v", invalid)
		}
		if _, err := AmountIn(one, two, invalid); err == nil {
			t.Errorf("accepted reserve %v", invalid)
		}
	}
	if _, err := AmountOut(one, one, two); err == nil {
		t.Fatal("zero output after rounding")
	}
	if _, err := AmountIn(two, one, two); err == nil {
		t.Fatal("cannot withdraw the entire reserve")
	}
	// The final quotient fits but the Router multiplication would overflow.
	if _, err := AmountOut(new(big.Int).Lsh(one, 242), one, big.NewInt(4)); err == nil {
		t.Fatal("overflowing intermediate accepted")
	}
	large := new(big.Int).Lsh(one, 100)
	got, err := AmountOut(large, large, large)
	if err != nil || got.String() != "633032026897451228031520123836" {
		t.Fatalf("large out=%v err=%v", got, err)
	}
}
