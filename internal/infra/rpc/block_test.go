package rpc

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

type rpcReply string

func TestBlockAtNumber(t *testing.T) {
	r := rpcReply(`{"number":"0x10","timestamp":"0x1","hash":"` + common.HexToHash("0x2").Hex() + `"}`)
	if b, err := BlockAt(t.Context(), r, 71, 16); err != nil || b.Timestamp != 1 {
		t.Fatal(b, err)
	}
	if _, err := BlockAt(t.Context(), r, 71, 17); err == nil {
		t.Fatal("wrong block")
	}
}

func (r rpcReply) Call(_ context.Context, _ int, _ string, result any, args ...any) error {
	return json.Unmarshal([]byte(r), result)
}

func TestLatestBlockFields(t *testing.T) {
	hash := common.HexToHash("0x1").Hex()
	for _, raw := range []string{"null", `{"number":"0x1","timestamp":"0x2"}`, `{"hash":"` + hash + `","timestamp":"0x2"}`, `{"hash":"` + hash + `","number":"0x1"}`} {
		if _, err := LatestBlock(t.Context(), rpcReply(raw), 71); err == nil {
			t.Fatal(raw)
		}
	}
}
