package rpc

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

type unexpectedPayment struct{ t *testing.T }

func (u unexpectedPayment) Call(context.Context, int, string, any, ...any) error {
	u.t.Fatal("invalid amount reached RPC")
	return nil
}

func TestAggregate3ValueRejectsInvalidValue(t *testing.T) {
	for _, v := range []*big.Int{nil, big.NewInt(-1), new(big.Int).Lsh(big.NewInt(1), 255)} {
		calls := []Call3Value{{Target: common.HexToAddress("0x1"), Value: v}, {Target: common.HexToAddress("0x2"), Value: v}}
		if _, err := Aggregate3Value(t.Context(), unexpectedPayment{t}, 71, common.HexToHash("0x1"), common.HexToAddress("0x3"), calls); err == nil {
			t.Fatal(v)
		}
	}
}

func TestAggregate3FailureAndMalformed(t *testing.T) {
	hash := common.HexToHash("0x1")
	target := common.HexToAddress("0x2")
	raw, err := multicallABI.Methods["aggregate3"].Outputs.Pack([]Result3{{Success: false}, {Success: true, ReturnData: []byte{7}}})
	if err != nil {
		t.Fatal(err)
	}
	calls := []Call3{{Target: target, AllowFailure: true}, {Target: target}}
	for i, b := range [][]byte{raw, raw[:len(raw)-1], append(raw, 0)} {
		got, err := Aggregate3(t.Context(), rpcReply(`"`+hexutil.Encode(b)+`"`), 71, hash, target, calls)
		if i == 0 {
			if err != nil || len(got) != 2 || got[0].Success || !got[1].Success || got[1].ReturnData[0] != 7 {
				t.Fatal(got, err)
			}
		} else if err == nil {
			t.Fatal("accepted malformed response")
		}
	}
}
