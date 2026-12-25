package service

import (
	"math/big"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
)

type AnnualizedRate struct {
	Percent  *string `json:"percent"`
	Kind     string  `json:"kind"`
	FeeBasis string  `json:"feeBasis"`
}

func posPoolRate(p pospool.Pool, es pospool.Rate, core pospool.CoreRate) (AnnualizedRate, *string) {
	annual := AnnualizedRate{Kind: "unknown", FeeBasis: "unknown"}
	if n := es.Annual; n != nil && n.Sign() > 0 {
		value := formatRat(new(big.Rat).SetFrac(n, big.NewInt(100)), 2)
		annual.Percent = &value
		if p.Type == pospool.Standard {
			annual.Kind = "apr"
			annual.FeeBasis = "gross"
		} else {
			annual.Kind = "apr"
		}
	}
	if n := core.Hourly; n != nil && n.Sign() > 0 && n.Cmp(big.NewInt(1_000_000_000)) < 0 {
		// PHX V2 compounds an hourly ratio. Use exponentiation of integers,
		// keeping full precision until the final percentage is displayed.
		base := big.NewInt(1_000_000_000)
		hours := big.NewInt(365 * 24)
		num := new(big.Int).Exp(new(big.Int).Add(n, base), hours, nil)
		den := new(big.Int).Exp(base, hours, nil)
		// Round the positive gain to the nearest basis point, ties up.
		// Dividing directly avoids reducing two very large integers by their GCD.
		num.Sub(num, den).Mul(num, big.NewInt(10_000))
		bps, rem := new(big.Int).QuoRem(num, den, new(big.Int))
		if rem.Lsh(rem, 1).Cmp(den) >= 0 {
			bps.Add(bps, big.NewInt(1))
		}
		v := formatUnits(bps, 2)
		annual = AnnualizedRate{Percent: &v, Kind: "apy", FeeBasis: "gross"}
	}
	// Nucleon and SHUI expose their Core bridge's mapped address on eSpace.
	if es.MappedBridge != core.MappedBridge {
		return annual, nil
	}
	share := big.NewRat(1, 1)
	apply := func(n *big.Int, min, den int64) bool {
		if n == nil || n.Cmp(big.NewInt(min)) < 0 || n.Cmp(big.NewInt(den)) > 0 {
			return false
		}
		share.Mul(share, new(big.Rat).SetFrac(n, big.NewInt(den)))
		return true
	}
	// Pool user shares must be positive. A bridge's remainder is base minus its fee.
	if !apply(core.Share, 1, 10000) || !apply(core.BridgeShare, 0, 1_000_000_000) ||
		(p.Type == pospool.Standard && !apply(es.Share, 1, 10000)) {
		return annual, nil
	}
	fee := new(big.Rat).Sub(big.NewRat(1, 1), share)
	v := formatRat(fee.Mul(fee, big.NewRat(100, 1)), 18)
	return annual, &v
}
