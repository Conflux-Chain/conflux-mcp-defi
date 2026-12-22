package swappi

import (
	"bytes"
	"context"
	"errors"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
)

var pricingABI = mustABI(`[
	{"type":"function","name":"getAmountsOut","inputs":[{"type":"uint256"},{"type":"address[]"}],"outputs":[{"type":"uint256[]"}]},
	{"type":"function","name":"getAmountsIn","inputs":[{"type":"uint256"},{"type":"address[]"}],"outputs":[{"type":"uint256[]"}]}
]`)

const (
	feeMultiplier = 9975
	feeBase       = 10000
)

var errLiquidity = errors.New("insufficient liquidity for Swappi swap")

func positiveUint(n *big.Int, bits int) bool {
	return n != nil && n.Sign() > 0 && n.BitLen() <= bits
}

// SwappiPair._update stores balances as uint112. A valid Router calculation
// can still revert when the pair receives the input for this hop.
func fitsPairBalance(reserveIn, in *big.Int) bool {
	return new(big.Int).Add(reserveIn, in).BitLen() <= 112
}

// AmountOut applies the Router's 25 bps fee and rounds down for one hop.
func AmountOut(in, reserveIn, reserveOut *big.Int) (*big.Int, error) {
	if !positiveUint(in, 256) || !positiveUint(reserveIn, 112) || !positiveUint(reserveOut, 112) {
		return nil, errLiquidity
	}
	adjusted := new(big.Int).Mul(in, big.NewInt(feeMultiplier))
	numerator := new(big.Int).Mul(adjusted, reserveOut)
	denominator := new(big.Int).Mul(reserveIn, big.NewInt(feeBase))
	denominator.Add(denominator, adjusted)
	// The Router uses checked uint256 arithmetic even before division.
	if numerator.BitLen() > 256 || denominator.BitLen() > 256 || numerator.Cmp(denominator) < 0 || !fitsPairBalance(reserveIn, in) {
		return nil, errLiquidity
	}
	return numerator.Quo(numerator, denominator), nil
}

// AmountIn works backwards. The Router always adds one, even on exact division.
func AmountIn(out, reserveIn, reserveOut *big.Int) (*big.Int, error) {
	if !positiveUint(out, 256) || !positiveUint(reserveIn, 112) || !positiveUint(reserveOut, 112) || out.Cmp(reserveOut) >= 0 {
		return nil, errLiquidity
	}
	// Both reserves and out fit uint112, so these products fit uint256.
	numerator := new(big.Int).Mul(reserveIn, out)
	numerator.Mul(numerator, big.NewInt(feeBase))
	denominator := new(big.Int).Sub(reserveOut, out)
	denominator.Mul(denominator, big.NewInt(feeMultiplier))
	in := numerator.Quo(numerator, denominator)
	in.Add(in, big.NewInt(1))
	if !fitsPairBalance(reserveIn, in) {
		return nil, errLiquidity
	}
	return in, nil
}

// VerifyQuote checks all hop amounts at the exact canonical block of the snapshot.
func (c *Client) VerifyQuote(ctx context.Context, chainID int, hash common.Hash, path []common.Address, amounts []*big.Int, exactIn bool) error {
	d, err := DeploymentFor(chainID)
	if err != nil {
		return err
	}
	if c == nil || !c.ready(chainID) || hash == (common.Hash{}) || len(path) < 2 || len(path) > 4 || len(amounts) != len(path) {
		return errors.New("invalid Swappi quote for verification")
	}
	for _, v := range amounts {
		if !positiveUint(v, 256) {
			return errors.New("invalid Swappi amount for verification")
		}
	}
	method, fixed := "getAmountsOut", amounts[0]
	if !exactIn {
		method, fixed = "getAmountsIn", amounts[len(amounts)-1]
	}
	data, err := pricingABI.Pack(method, fixed, path)
	if err != nil {
		return errors.New("cannot encode Swappi Router quote")
	}
	raw, err := c.call(ctx, chainID, d.Router, data, hash)
	if err != nil {
		return err
	}
	// Compare canonical ABI bytes to reject malformed or truncated arrays too.
	want, err := pricingABI.Methods[method].Outputs.Pack(amounts)
	if err != nil || !bytes.Equal(raw, want) {
		return errors.New("Swappi Router quote mismatch, request a new quote")
	}
	return nil
}
