package pospool

import (
	"bytes"
	"context"
	"errors"
	"math/big"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	ethrpc "github.com/ethereum/go-ethereum/rpc"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

// CoreClient reads public pool metadata only. It has no wallet input.
type CoreClient struct{ mainnet, testnet *ethrpc.Client }

func NewCoreClient(mainnetURL, testnetURL string) (*CoreClient, error) {
	mainnet, err := ethrpc.DialHTTP(mainnetURL)
	if err != nil {
		return nil, errors.New("invalid mainnet Core RPC endpoint")
	}
	testnet, err := ethrpc.DialHTTP(testnetURL)
	if err != nil {
		mainnet.Close()
		return nil, errors.New("invalid testnet Core RPC endpoint")
	}
	return &CoreClient{mainnet: mainnet, testnet: testnet}, nil
}

func (c *CoreClient) Close() {
	if c == nil {
		return
	}
	if c.mainnet != nil {
		c.mainnet.Close()
	}
	if c.testnet != nil {
		c.testnet.Close()
	}
}

// Share in basis points, remaining bridge share and hourly return in billionths.
type CoreRate struct {
	Share, BridgeShare, Hourly *big.Int
	MappedBridge               common.Address
}

type bridge struct {
	eSpaceID      int
	address, pool common.Address
}

func (br bridge) mappedAddress() common.Address {
	return common.BytesToAddress(crypto.Keccak256(br.address.Bytes()))
}

// Core Space bridge and upstream pool addresses used as Multicall3 targets.
// Read back both endpoints at the same epoch before trusting any value.
var bridges = map[common.Address]bridge{
	// PHX V1 is omitted: its bridge's full distribution rules are unverified.
	common.HexToAddress(abcPool): {
		eSpaceID: 1030,
		address:  common.HexToAddress("0x8dc66bb7363c4cbda31d82e5c9a8e92970933c26"),
		pool:     common.HexToAddress("0x84c9fe134d33f61ae7a823ddf623223fb95d2113")},
	common.HexToAddress(phxV2Pool): {
		eSpaceID: 1030,
		address:  common.HexToAddress("0x85563039ad8725c6e812b750d666fab95bb50a81"),
		pool:     common.HexToAddress("0x868bd2edb59558c25f77b376a2efd814e7e356da")},
	common.HexToAddress(nucleonPool): {
		eSpaceID: 1030,
		address:  common.HexToAddress("0x8098ad6ca907cee2cd64ecfc90f30a8e21311c87"),
		pool:     common.HexToAddress("0x8515d9c04967eac70db5ff8043293d3a13fc5b2e")},
	common.HexToAddress(shuiPool): {
		eSpaceID: 1030,
		address:  common.HexToAddress("0x80d78c94e2502cc199cec9614272bf8541de4cf7"),
		pool:     common.HexToAddress("0x8d231f47db216d55bfa1bccb6402716f6715b1d4")},
	common.HexToAddress(test5Pool): {
		eSpaceID: 71,
		address:  common.HexToAddress("0x8f3e66b315ab19bec217fb94e0c578eddf0abf0a"),
		pool:     common.HexToAddress("0x8979d09b0bf7c1e9cb291d496110619ff893240c")},
	common.HexToAddress(test6Pool): {
		eSpaceID: 71,
		address:  common.HexToAddress("0x8424c5736f99dcfe7deb1aa250b232eccf59610f"),
		pool:     common.HexToAddress("0x8a2321ac3e04a707e7f87e820c2bca6a0ff76435")},
}

func (c *CoreClient) Rates(ctx context.Context, id int, pools []Pool) map[common.Address]CoreRate {
	if c == nil {
		return nil
	}
	var client *ethrpc.Client
	var want hexutil.Uint64
	var multicall string
	switch id {
	case 1030:
		client, want, multicall = c.mainnet, 1029, "cfx:acevn2d3dr6vh4jca28c6cmvkktsg7r8n25vp9hnmw"
	case 71:
		client, want, multicall = c.testnet, 1, "cfxtest:acay1u1fj9bz93334efs447tx1x6y5p61a944zyy47"
	default:
		return nil
	}
	if client == nil {
		return nil
	}
	var batch coreBatch
	reads := make(map[common.Address]*bridgeReads)
	for _, p := range pools {
		if br, ok := bridges[p.Address]; ok && br.eSpaceID == id {
			reads[p.Address] = batch.addBridge(p, br)
		}
	}
	if len(batch.calls) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var status struct {
		ChainID hexutil.Uint64 `json:"chainId"`
	}
	var epoch hexutil.Uint64
	if client.CallContext(ctx, &status, "cfx_getStatus") != nil || status.ChainID != want ||
		client.CallContext(ctx, &epoch, "cfx_epochNumber", "latest_state") != nil || epoch == 0 {
		return nil
	}
	results, err := rpc.Aggregate3With(batch.calls, func(data []byte) ([]byte, error) {
		msg := map[string]string{"to": multicall, "data": hexutil.Encode(data)}
		var raw hexutil.Bytes
		err := client.CallContext(ctx, &raw, "cfx_call", msg, epoch)
		return raw, err
	})
	if err != nil {
		return nil
	}
	for i, result := range results {
		if result.Success {
			*batch.fields[i] = result.ReturnData
		}
	}
	out := make(map[common.Address]CoreRate, len(reads))
	for addr, r := range reads {
		out[addr] = r.rate()
	}
	return out
}

// Each subcall writes to a named field. Failed calls leave that field unset.
type coreBatch struct {
	calls  []rpc.Call3
	fields []*coreValue
}

type coreValue []byte

func (v coreValue) word() *big.Int {
	if len(v) != 32 {
		return nil
	}
	return new(big.Int).SetBytes(v)
}

func (v coreValue) matches(addr common.Address) bool {
	return bytes.Equal(v, common.LeftPadBytes(addr.Bytes(), 32))
}

type bridgeReads struct {
	p                                Pool
	br                               bridge
	entry, upstream, receipt, mapped coreValue
	share, base, fee, hourly         coreValue
}

// Only call allowlisted targets. Verify the returned associations before using any rates.
func (b *coreBatch) addBridge(p Pool, br bridge) *bridgeReads {
	r := &bridgeReads{p: p, br: br}
	add := func(field *coreValue, target common.Address, sig string, args ...[]byte) {
		b.calls = append(b.calls, rpc.Call3{Target: target, AllowFailure: true, CallData: callData(sig, args...)})
		b.fields = append(b.fields, field)
	}
	switch p.Address {
	case common.HexToAddress(nucleonPool):
		add(&r.entry, br.address, "eSpaceExroomAddress()")
		add(&r.receipt, br.address, "xCFXAddress()")
		add(&r.mapped, br.address, "bridgeeSpaceAddress()")
		add(&r.upstream, br.address, "getPoolAddress()")
		add(&r.share, br.address, "poolUserShareRatio()")
		return r
	case common.HexToAddress(shuiPool), common.HexToAddress(phxV2Pool):
		if p.Address == common.HexToAddress(shuiPool) {
			add(&r.entry, br.address, "sCFXAddr()")
		} else {
			add(&r.entry, br.address, "eSpacePoolAddr()")
			add(&r.hourly, br.address, "poolAPR()")
		}
		add(&r.upstream, br.address, "posPoolAddr()")
		add(&r.base, br.address, "RATIO_BASE()")
		add(&r.fee, br.address, "poolShareRatio()")
	default:
		add(&r.entry, br.address, "eSpacePoolAddress()")
		add(&r.upstream, br.address, "poolAddress()")
	}
	add(&r.share, br.pool, "_userShareRatio(address)", br.address.Bytes())
	return r
}

func (r *bridgeReads) rate() CoreRate {
	if !r.entry.matches(r.p.Address) {
		return CoreRate{}
	}
	if r.p.Address == common.HexToAddress(nucleonPool) {
		return r.nucleonRate()
	}
	if !r.upstream.matches(r.br.pool) {
		return CoreRate{}
	}
	rate := CoreRate{Share: r.share.word()}
	switch r.p.Address {
	case common.HexToAddress(shuiPool), common.HexToAddress(phxV2Pool):
		base := r.base.word()
		if base == nil || base.Cmp(big.NewInt(1_000_000_000)) != 0 {
			return CoreRate{}
		}
		if r.p.Address == common.HexToAddress(shuiPool) {
			rate.MappedBridge = r.br.mappedAddress()
		} else {
			rate.Hourly = r.hourly.word()
		}
		if fee := r.fee.word(); fee != nil {
			rate.BridgeShare = new(big.Int).Sub(base, fee)
		}
	case common.HexToAddress(abcPool), common.HexToAddress(test5Pool), common.HexToAddress(test6Pool):
		// These bridges pass all received interest to their eSpace pool.
		rate.BridgeShare = big.NewInt(1_000_000_000)
	}
	return rate
}

func (r *bridgeReads) nucleonRate() CoreRate {
	mapped := r.br.mappedAddress()
	if !r.receipt.matches(r.p.ReceiptToken) || !r.mapped.matches(mapped) {
		return CoreRate{}
	}
	// Only the verified single upstream is known to pass through all rewards.
	// Compare the entire ABI address[] encoding (offset, length, address).
	var expected [3 * 32]byte
	expected[31], expected[63] = 32, 1
	copy(expected[len(expected)-common.AddressLength:], r.br.pool.Bytes())
	if !bytes.Equal(r.upstream, expected[:]) {
		return CoreRate{}
	}
	share := r.share.word()
	if share == nil || share.Sign() == 0 || share.Cmp(big.NewInt(10000)) > 0 {
		return CoreRate{}
	}
	return CoreRate{
		Share:        big.NewInt(10000),
		BridgeShare:  new(big.Int).Mul(share, big.NewInt(100_000)), // basis points to billionths
		MappedBridge: mapped,
	}
}
