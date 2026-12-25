package postest

import (
	"fmt"
	"strings"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

// Use an independent ABI to inspect the actual cfx_call sent over HTTP.
var aggregate3Inputs = func() abi.Arguments {
	a, err := abi.JSON(strings.NewReader(`[{
		"type":"function","name":"aggregate3",
		"inputs":[{"type":"tuple[]","components":[
			{"name":"target","type":"address"},{"name":"allowFailure","type":"bool"},{"name":"callData","type":"bytes"}]}]
	}]`))
	if err != nil {
		panic(err)
	}
	return a.Methods["aggregate3"].Inputs
}()

func CoreCalls(id int, msg map[string]string) ([]rpc.Call3, error) {
	want := map[int]string{
		1030: "cfx:acevn2d3dr6vh4jca28c6cmvkktsg7r8n25vp9hnmw",
		71:   "cfxtest:acay1u1fj9bz93334efs447tx1x6y5p61a944zyy47",
	}
	if len(msg) != 2 || want[id] == "" || msg["to"] != want[id] || !strings.HasPrefix(msg["data"], "0x82ad56cb") {
		return nil, fmt.Errorf("expected Core Multicall3 aggregate3 on network %d", id)
	}
	data, err := hexutil.Decode(msg["data"])
	if err != nil {
		return nil, err
	}
	args, err := aggregate3Inputs.Unpack(data[4:])
	if err != nil {
		return nil, err
	}
	var calls []rpc.Call3
	if err := aggregate3Inputs.Copy(&calls, args); err != nil {
		return nil, err
	}
	for _, call := range calls {
		if !call.AllowFailure {
			return nil, fmt.Errorf("rate read cannot fail independently")
		}
	}
	return calls, nil
}
