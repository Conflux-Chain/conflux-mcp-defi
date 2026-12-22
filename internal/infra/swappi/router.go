package swappi

import (
	"errors"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
)

var routerABI = mustABI(`[
	{"type":"function","name":"swapExactETHForTokens","inputs":[{"type":"uint256"},{"type":"address[]"},{"type":"address"},{"type":"uint256"}]},
	{"type":"function","name":"swapETHForExactTokens","inputs":[{"type":"uint256"},{"type":"address[]"},{"type":"address"},{"type":"uint256"}]},
	{"type":"function","name":"swapExactTokensForETH","inputs":[{"type":"uint256"},{"type":"uint256"},{"type":"address[]"},{"type":"address"},{"type":"uint256"}]},
	{"type":"function","name":"swapTokensForExactETH","inputs":[{"type":"uint256"},{"type":"uint256"},{"type":"address[]"},{"type":"address"},{"type":"uint256"}]},
	{"type":"function","name":"swapExactTokensForTokens","inputs":[{"type":"uint256"},{"type":"uint256"},{"type":"address[]"},{"type":"address"},{"type":"uint256"}]},
	{"type":"function","name":"swapTokensForExactTokens","inputs":[{"type":"uint256"},{"type":"uint256"},{"type":"address[]"},{"type":"address"},{"type":"uint256"}]}
]`)

// RouterSwap uses the full verified path, including WCFX for native endpoints.
type RouterSwap struct {
	NativeIn, NativeOut, ExactIn bool
	Fixed, Limit                 *big.Int
	Path                         []common.Address
	Recipient                    common.Address
	Deadline                     uint64
}

func (s RouterSwap) Encode() ([]byte, error) {
	if !positiveUint(s.Fixed, 256) || !positiveUint(s.Limit, 256) || s.Recipient == (common.Address{}) || s.Deadline == 0 ||
		len(s.Path) < 2 || len(s.Path) > 4 || s.NativeIn && s.NativeOut {
		return nil, errors.New("invalid Swappi Router swap")
	}
	deadline := new(big.Int).SetUint64(s.Deadline)
	// For CFX payments the input amount is sent as value, not a calldata argument.
	if s.NativeIn {
		if s.ExactIn {
			return routerABI.Pack("swapExactETHForTokens", s.Limit, s.Path, s.Recipient, deadline)
		}
		return routerABI.Pack("swapETHForExactTokens", s.Fixed, s.Path, s.Recipient, deadline)
	}
	exactIn, exactOut := "swapExactTokensForTokens", "swapTokensForExactTokens"
	if s.NativeOut {
		exactIn, exactOut = "swapExactTokensForETH", "swapTokensForExactETH"
	}
	method := exactIn
	if !s.ExactIn {
		method = exactOut
	}
	return routerABI.Pack(method, s.Fixed, s.Limit, s.Path, s.Recipient, deadline)
}
