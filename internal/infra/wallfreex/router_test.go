package wallfreex

import (
	"bytes"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

func TestRouterMulticall(t *testing.T) {
	a, b, c := common.HexToAddress("0x01"), common.HexToAddress("0x02"), common.HexToAddress("0x03")
	router, owner := common.HexToAddress("0x11"), common.HexToAddress("0x22")
	typ, err := abi.NewType("bytes[]", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []bool{true, false} {
		for _, native := range []string{"in", "out", "neither"} {
			s := RouterSwap{Router: router, Recipient: owner, Deadline: 42, ExactIn: input, NativeIn: native == "in", NativeOut: native == "out",
				Legs: []Leg{
					{[]Hop{{a, b, common.HexToAddress("0x10"), 500}, {b, c, common.HexToAddress("0x20"), 3000}}, big.NewInt(61), big.NewInt(54)},
					{[]Hop{{a, c, common.HexToAddress("0x30"), 10000}}, big.NewInt(39), big.NewInt(37)},
				}}
			data, err := s.Encode()
			if err != nil || hexutil.Encode(data[:4]) != "0xac9650d8" {
				t.Fatal(err)
			}
			decoded, err := (abi.Arguments{{Type: typ}}).Unpack(data[4:])
			if err != nil {
				t.Fatal(err)
			}
			calls := decoded[0].([][]byte)
			expected := 2
			if native != "neither" {
				expected++
			}
			if len(calls) != expected {
				t.Fatal(len(calls))
			}
			recipient := owner
			if s.NativeOut {
				recipient = router
			}
			selector := "0xc04b8d59"
			paths := []string{a.Hex() + "0001f4" + b.Hex()[2:] + "000bb8" + c.Hex()[2:], a.Hex() + "002710" + c.Hex()[2:]}
			if !input {
				selector = "0xf28c0498"
				paths = []string{c.Hex() + "000bb8" + b.Hex()[2:] + "0001f4" + a.Hex()[2:], c.Hex() + "002710" + a.Hex()[2:]}
			}
			for i, leg := range s.Legs {
				data := calls[i]
				word := func(j int) *big.Int { return new(big.Int).SetBytes(data[4+j*32 : 4+(j+1)*32]) }
				if hexutil.Encode(data[:4]) != selector || word(0).Int64() != 32 || word(1).Int64() != 160 || word(2).Cmp(recipient.Big()) != 0 || word(3).Int64() != 42 || word(4).Cmp(leg.Fixed) != 0 || word(5).Cmp(leg.Limit) != 0 || !bytes.Equal(data[228:228+int(word(6).Int64())], common.FromHex(paths[i])) {
					t.Fatal(hexutil.Encode(data))
				}
			}
			if s.NativeIn && hexutil.Encode(calls[2]) != "0x12210e8a" {
				t.Fatal("missing refund")
			}
			if s.NativeOut && (hexutil.Encode(calls[2][:4]) != "0x49404b7c" || new(big.Int).SetBytes(calls[2][4:36]).Int64() != map[bool]int64{true: 91, false: 100}[input] || common.BytesToAddress(calls[2][36:]) != owner) {
				t.Fatal("invalid unwrap")
			}
		}
	}
}
