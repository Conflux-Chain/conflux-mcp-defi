package wallfreex

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

type deployRPC struct{ fault string }

func (r deployRPC) Call(ctx context.Context, id int, m string, result any, args ...any) error {
	d, err := DeploymentFor(id)
	if err != nil {
		return err
	}
	var reply any
	switch m {
	case "eth_chainId":
		reply = hexutil.EncodeUint64(uint64(id))
		if r.fault == "chain" {
			reply = "0x1"
		}
	case "eth_getBlockByNumber":
		reply = map[string]any{"hash": common.HexToHash("0x1"), "number": "0x1", "timestamp": "0x2"}
	case "eth_getCode":
		reply = "0x1234"
		if r.fault == args[0] {
			reply = "0x"
		}
	case "eth_call":
		tx := args[0].(map[string]string)
		switch tx["data"] {
		case "0xc45a0155":
			reply = common.BytesToHash(d.Factory[:])
		case "0x4aa4a4fc":
			reply = common.BytesToHash(d.WCFX[:])
		default:
			return errors.New("unexpected method")
		}
		if r.fault == tx["to"]+tx["data"] {
			reply = common.Hash{}
		}
	default:
		return errors.New("unknown")
	}
	raw, _ := json.Marshal(reply)
	return json.Unmarshal(raw, result)
}

func TestWallFreeXVerification(t *testing.T) {
	for _, id := range []int{71, 1030} {
		d, _ := DeploymentFor(id)
		for _, fault := range []string{"", "chain", d.Factory.Hex(), d.Quoter.Hex(), d.Router.Hex(), d.Multicall3.Hex(), d.Router.Hex() + "0x4aa4a4fc", d.Quoter.Hex() + "0xc45a0155"} {
			c := NewClient(deployRPC{fault}, nil, "")
			err := c.Verify(t.Context(), id)
			if (err == nil) != (fault == "") || c.Ready(id) != (fault == "") || c.Ready(1101-id) {
				t.Fatal(id, fault, err)
			}
		}
	}
}
