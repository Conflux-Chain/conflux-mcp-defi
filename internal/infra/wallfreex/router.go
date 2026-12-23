package wallfreex

import (
	"errors"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
)

// The two router tuples differ in the meaning of the last two words only.
var routerABI = mustABI(`[
{"type":"function","name":"exactInput","inputs":[{"type":"tuple","components":[{"name":"path","type":"bytes"},{"name":"recipient","type":"address"},{"name":"deadline","type":"uint256"},{"name":"fixed","type":"uint256"},{"name":"limit","type":"uint256"}]}]},
{"type":"function","name":"exactOutput","inputs":[{"type":"tuple","components":[{"name":"path","type":"bytes"},{"name":"recipient","type":"address"},{"name":"deadline","type":"uint256"},{"name":"fixed","type":"uint256"},{"name":"limit","type":"uint256"}]}]},
{"type":"function","name":"multicall","inputs":[{"type":"bytes[]"}]},
{"type":"function","name":"refundETH","inputs":[]},
{"type":"function","name":"unwrapWETH9","inputs":[{"type":"uint256"},{"type":"address"}]}
]`)

type Leg struct {
	Hops         []Hop
	Fixed, Limit *big.Int
}

type RouterSwap struct {
	Legs                         []Leg
	ExactIn, NativeIn, NativeOut bool
	Router, Recipient            common.Address
	Deadline                     uint64
}

type routerParams struct {
	Path                   []byte
	Recipient              common.Address
	Deadline, Fixed, Limit *big.Int
}

func (s RouterSwap) Encode() ([]byte, error) {
	if len(s.Legs) == 0 || s.Deadline == 0 || s.Router == (common.Address{}) || s.Recipient == (common.Address{}) || s.NativeIn && s.NativeOut {
		return nil, errors.New("invalid WallFreeX swap")
	}
	method := "exactInput"
	if !s.ExactIn {
		method = "exactOutput"
	}
	recipient := s.Recipient
	if s.NativeOut {
		recipient = s.Router
	}
	var calls [][]byte
	minimum := new(big.Int)
	for _, leg := range s.Legs {
		if !positive(leg.Fixed) || !positive(leg.Limit) || len(leg.Hops) == 0 {
			return nil, errRoute
		}
		if s.ExactIn {
			minimum.Add(minimum, leg.Limit)
		} else {
			minimum.Add(minimum, leg.Fixed)
		}
		if minimum.BitLen() > 256 {
			return nil, errRoute
		}
		params := routerParams{Path: encodePath(leg.Hops, s.ExactIn), Recipient: recipient, Deadline: new(big.Int).SetUint64(s.Deadline), Fixed: leg.Fixed, Limit: leg.Limit}
		data, err := routerABI.Pack(method, params)
		if err != nil {
			return nil, err
		}
		calls = append(calls, data)
	}
	if s.NativeIn {
		calls = append(calls, routerABI.Methods["refundETH"].ID)
	}
	if s.NativeOut {
		data, err := routerABI.Pack("unwrapWETH9", minimum, s.Recipient)
		if err != nil {
			return nil, err
		}
		calls = append(calls, data)
	}
	return routerABI.Pack("multicall", calls)
}
