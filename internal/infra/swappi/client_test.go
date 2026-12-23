package swappi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	ethrpc "github.com/ethereum/go-ethereum/rpc"
)

var (
	testIn  = common.HexToAddress("0x02")
	testOut = common.HexToAddress("0x01")
)

type rpcFixture struct {
	mu       sync.Mutex
	requests []string
	block    int64
	fault    string
	issued   map[common.Address]int
}

func (r *rpcFixture) Call(ctx context.Context, id int, method string, result any, args ...any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.requests = append(r.requests, method)
	var reply any
	d, err := DeploymentFor(id)
	if err != nil {
		return err
	}
	hash := common.BigToHash(big.NewInt(r.block + 1))
	switch method {
	case "eth_chainId":
		if _, ok := ctx.Deadline(); !ok {
			return errors.New("missing refresh deadline")
		}
		reply = hexutil.EncodeUint64(uint64(id))
		if r.fault == "network" {
			reply = "0x1"
		}
	case "eth_getCode":
		if len(args) != 2 || args[0] != d.Multicall3.Hex() {
			return errors.New("wrong Multicall3")
		}
		reply = "0x6080"
		if r.fault == "code" {
			reply = "0x"
		}
	case "eth_getBlockByNumber":
		if len(args) != 2 || args[0] != "latest" || args[1] != false {
			return errors.New("wrong header request")
		}
		reply = map[string]any{"number": hexutil.EncodeUint64(uint64(r.block)), "timestamp": "0x1234", "hash": hash}
		if r.fault == "header" {
			reply = map[string]any{"hash": hash}
		}
	case "eth_call":
		var call struct {
			To   common.Address
			Data hexutil.Bytes
		}
		var block ethrpc.BlockNumberOrHash
		if len(args) != 2 || asJSON(args[0], &call) != nil || asJSON(args[1], &block) != nil || block.BlockHash == nil || *block.BlockHash != hash || !block.RequireCanonical || block.BlockNumber != nil {
			return errors.New("call not pinned to canonical block")
		}
		switch {
		case call.To == d.Router && call.Data.String() == "0xc45a0155":
			reply = common.BytesToHash(d.Factory[:])
			if r.fault == "factory" {
				reply = common.Hash{}
			}
		case call.To == d.Router && call.Data.String() == "0xad5c4648":
			reply = common.BytesToHash(d.WCFX[:])
			if r.fault == "WETH" {
				reply = common.Hash{}
			}
		case call.To == d.Multicall3 && len(call.Data) > 4 && hexutil.Encode(call.Data[:4]) == "0x82ad56cb":
			return r.aggregate(id, d, call.Data[4:], result)
		default:
			return fmt.Errorf("unexpected eth_call %s: %x", call.To, []byte(call.Data))
		}
	default:
		return fmt.Errorf("unexpected method %s", method)
	}
	return asJSON(reply, result)
}

func asJSON(v, out any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

var multicallABI = mustABI(`[{
	"type":"function","name":"aggregate3",
	"inputs":[{"name":"calls","type":"tuple[]","components":[
		{"name":"target","type":"address"},{"name":"allowFailure","type":"bool"},{"name":"callData","type":"bytes"}
	]}],
	"outputs":[{"name":"returnData","type":"tuple[]","components":[
		{"name":"success","type":"bool"},{"name":"returnData","type":"bytes"}
	]}]
}]`)

// Decode the wire request and admit only sorted Factory lookups or previously issued pools.
func (r *rpcFixture) aggregate(id int, d Deployment, data []byte, result any) error {
	method := multicallABI.Methods["aggregate3"]
	inputs, err := method.Inputs.Unpack(data)
	if err != nil {
		return err
	}
	type call struct {
		Target       common.Address
		AllowFailure bool
		CallData     []byte
	}
	calls := *abi.ConvertType(inputs[0], new([]call)).(*[]call)
	type output struct {
		Success    bool
		ReturnData []byte
	}
	outputs := make([]output, len(calls))
	if r.issued == nil {
		r.issued = make(map[common.Address]int)
	}
	seen := map[string]bool{}
	stage := ""
	for i, c := range calls {
		key := string(c.Target[:]) + string(c.CallData)
		if seen[key] || c.AllowFailure {
			return errors.New("duplicate or optional call")
		}
		seen[key] = true
		var value []byte
		switch {
		case c.Target == d.Factory && len(c.CallData) == 68 && hexutil.Encode(c.CallData[:4]) == "0xe6a43905" && stage != "reserves":
			stage = "pairs"
			a, b := common.BytesToAddress(c.CallData[4:36]), common.BytesToAddress(c.CallData[36:])
			if a.Cmp(b) >= 0 || a == (common.Address{}) {
				return errors.New("invalid token order")
			}
			addr := fixtureAddress(id, a, b)
			if r.fault == "absent" || (r.fault == "missing direct" && a == testOut && b == testIn) {
				addr = common.Address{}
			}
			r.issued[addr] = id
			value = common.LeftPadBytes(addr[:], 32)
		case c.Target != (common.Address{}) && r.issued[c.Target] == id && hexutil.Encode(c.CallData) == "0x0902f1ac" && stage != "pairs":
			stage = "reserves"
			value = make([]byte, 96)
			if r.fault != "empty" {
				value[31], value[63] = byte(10+r.block), 20
			}
			// CALL to a no-longer-deployed contract succeeds with zero return bytes.
			if r.fault == "missing direct" && c.Target == fixtureAddress(id, testOut, testIn) {
				value = nil
			}
		default:
			return fmt.Errorf("unexpected subcall %s: %x", c.Target, c.CallData)
		}
		outputs[i] = output{true, value}
	}
	r.requests[len(r.requests)-1] = fmt.Sprintf("%s:%d", stage, len(calls))
	switch r.fault {
	case "reorg":
		return errors.New("non-canonical block")
	case "reorg during reserves":
		if stage == "reserves" {
			return errors.New("non-canonical block")
		}
	case "duplicate address":
		if stage == "pairs" {
			outputs[1].ReturnData = outputs[0].ReturnData
		}
	case "failed":
		outputs[0].Success = false
	case "short":
		outputs[0].ReturnData = outputs[0].ReturnData[:31]
	case "padding":
		outputs[0].ReturnData[0] = 1
	case "missing":
		outputs = outputs[1:]
	}
	raw, err := method.Outputs.Pack(outputs)
	if err != nil {
		return err
	}
	if r.fault == "truncated" {
		raw = raw[:len(raw)-1]
	}
	if r.fault == "alias" {
		copy(raw[96:128], raw[64:96])
	}
	return asJSON(hexutil.Bytes(raw), result)
}

func fixtureAddress(id int, a, b common.Address) common.Address {
	return common.BytesToAddress(crypto.Keccak256([]byte{byte(id)}, a[:], b[:]))
}

func (r *rpcFixture) check(t *testing.T, want ...string) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if !slices.Equal(r.requests, want) {
		t.Fatalf("requests=%v want %v", r.requests, want)
	}
	r.requests = nil
}

func TestSwappiDeployments(t *testing.T) {
	for _, tc := range []struct {
		id                    int
		router, factory, wcfx string
		count                 int
	}{
		{71, "0x4f2c7ccd7b8d7a05bae594697b31e493d3be4535", "0x36b83e0d41d1dd9c73a006f0c1cbc1f096e69e34", "0x2ed3dddae5b2f321af0806181fbfa6d049be47d8", 4},
		{1030, "0xe37b52296b0baa91412cd0cd97975b0805037b84", "0xe2a6f7c0ce4d5d300f97aa7e125455f5cd3342f5", "0x14b2d3bc65e74dae1030eafd8ac30c533c976a9b", 7},
	} {
		d, err := DeploymentFor(tc.id)
		if err != nil || d.Router != common.HexToAddress(tc.router) || d.Factory != common.HexToAddress(tc.factory) ||
			d.WCFX != common.HexToAddress(tc.wcfx) || d.Multicall3 != common.HexToAddress("0xeff0078910f638cd81996cc117bccd3edf2b072f") ||
			len(d.Candidates) != tc.count || !slices.Contains(d.Candidates, d.WCFX) {
			t.Fatalf("chain %d deployment=%+v err=%v", tc.id, d, err)
		}
		d.Candidates[0] = common.Address{}
		again, _ := DeploymentFor(tc.id)
		if slices.Contains(again.Candidates, common.Address{}) {
			t.Fatal("mutable deployment")
		}
	}
}

func TestSwappiChainIsolation(t *testing.T) {
	for _, fault := range []string{"network", "code", "factory", "WETH"} {
		t.Run(fault, func(t *testing.T) {
			r := &rpcFixture{fault: fault}
			c := NewClient(r)
			if err := c.Refresh(t.Context(), 71); err == nil {
				t.Fatal("accepted invalid deployment")
			}
			r.fault = ""
			if err := c.Refresh(t.Context(), 1030); err != nil {
				t.Fatal(err)
			}
			if _, err := c.Snapshot(t.Context(), 1030, testIn, testOut); err != nil {
				t.Fatal(err)
			}
			r.requests = nil
			if _, err := c.Snapshot(t.Context(), 71, testIn, testOut); err == nil {
				t.Fatal("unverified chain enabled")
			}
			if err := c.Refresh(t.Context(), 1); err == nil {
				t.Fatal("accepted unknown chain")
			}
			r.check(t)
			if err := c.Refresh(t.Context(), 71); err != nil {
				t.Fatal(err)
			}
			if _, err := c.Snapshot(t.Context(), 71, testIn, testOut); err != nil {
				t.Fatal(err)
			}
			r.check(t, "eth_chainId", "eth_getBlockByNumber", "eth_getCode", "eth_call", "eth_call", "pairs:6", "eth_getBlockByNumber", "pairs:9", "reserves:15")
		})
	}
}

func TestSwappiRefreshLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &rpcFixture{fault: "network"}
		c := NewClient(r)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() { defer close(done); c.RunRefresh(ctx, 71, time.Minute) }()
		synctest.Wait()
		r.check(t, "eth_chainId")
		r.mu.Lock()
		r.fault = ""
		r.mu.Unlock()
		time.Sleep(time.Minute)
		synctest.Wait()
		r.check(t, "eth_chainId", "eth_getBlockByNumber", "eth_getCode", "eth_call", "eth_call", "pairs:6")
		time.Sleep(time.Minute)
		synctest.Wait()
		r.check(t, "eth_getBlockByNumber", "pairs:6")
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("refresh did not stop")
		}
	})
}
