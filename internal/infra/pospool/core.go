package pospool

import (
	"bytes"
	"context"
	"errors"
	"math/big"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	ethrpc "github.com/ethereum/go-ethereum/rpc"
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
	eSpaceID          int
	account, upstream string
	address, pool     common.Address
}

func (br bridge) mappedAddress() common.Address {
	return common.BytesToAddress(crypto.Keccak256(br.address.Bytes()))
}

// Public deployments and the corresponding hex addresses for ABI parameters.
// Read back both endpoints at the same epoch before trusting any value.
var bridges = map[common.Address]bridge{
	// PHX V1 is omitted: its bridge's full distribution rules are unverified.
	common.HexToAddress(abcPool): {
		eSpaceID: 1030,
		account:  "cfx:acg6p471g28e3trdd0bsnwrj7ey1be36e2d3y69xdt", address: common.HexToAddress("0x8dc66bb7363c4cbda31d82e5c9a8e92970933c26"),
		upstream: "cfx:accpx9uxky39pg1hzav757vdej95w1kbcp13d0hvm7", pool: common.HexToAddress("0x84c9fe134d33f61ae7a823ddf623223fb95d2113")},
	common.HexToAddress(phxV2Pool): {
		eSpaceID: 1030,
		account:  "cfx:acczppb3z0dwnv1jcm5zbzxg9m6z1rjmueb8rajsb0", address: common.HexToAddress("0x85563039ad8725c6e812b750d666fab95bb50a81"),
		upstream: "cfx:acdj1y1r00mzvuw9s831rj1t5amst2405jv582syu0", pool: common.HexToAddress("0x868bd2edb59558c25f77b376a2efd814e7e356da")},
	common.HexToAddress(nucleonPool): {
		eSpaceID: 1030,
		account:  "cfx:acakvnnpzed6720rpx0t3ehxbmhccpj6u6hfyfr390", address: common.HexToAddress("0x8098ad6ca907cee2cd64ecfc90f30a8e21311c87"),
		pool: common.HexToAddress("0x8515d9c04967eac70db5ff8043293d3a13fc5b2e")},
	common.HexToAddress(shuiPool): {
		eSpaceID: 1030,
		account:  "cfx:acartdey6kjc3up335e0cuxw18cyd1wp864vnc52z5", address: common.HexToAddress("0x80d78c94e2502cc199cec9614272bf8541de4cf7"),
		upstream: "cfx:acgwgh4h5pu04zr9yg8p03acsf10sfrv4umctj7skd", pool: common.HexToAddress("0x8d231f47db216d55bfa1bccb6402716f6715b1d4")},
	common.HexToAddress(test5Pool): {
		eSpaceID: 71,
		account:  "cfxtest:achx63zxc0zvxt0cc973k2gftd078cz9bjjzaxn63r", address: common.HexToAddress("0x8f3e66b315ab19bec217fb94e0c578eddf0abf0a"),
		upstream: "cfxtest:ace1xye5bt56d4snfesyw2jupgt9ve3ebughhj8z1p", pool: common.HexToAddress("0x8979d09b0bf7c1e9cb291d496110619ff893240c")},
	common.HexToAddress(test6Pool): {
		eSpaceID: 71,
		account:  "cfxtest:accckvnxr8p739x77prmeyfwgn0p80nbb69zbcmkyr", address: common.HexToAddress("0x8424c5736f99dcfe7deb1aa250b232eccf59610f"),
		upstream: "cfxtest:acfcgjrph2cmsb9h9b9jedbn3kza975egytnzew4xr", pool: common.HexToAddress("0x8a2321ac3e04a707e7f87e820c2bca6a0ff76435")},
}

func (c *CoreClient) Rates(ctx context.Context, id int, pools []Pool) map[common.Address]CoreRate {
	if c == nil {
		return nil
	}
	var snap coreSnapshot
	var want hexutil.Uint64
	switch id {
	case 1030:
		snap.rpc, want = c.mainnet, 1029
	case 71:
		snap.rpc, want = c.testnet, 1
	default:
		return nil
	}
	if snap.rpc == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var status struct {
		ChainID hexutil.Uint64 `json:"chainId"`
	}
	if snap.rpc.CallContext(ctx, &status, "cfx_getStatus") != nil || status.ChainID != want ||
		snap.rpc.CallContext(ctx, &snap.epoch, "cfx_epochNumber", "latest_state") != nil || snap.epoch == 0 {
		return nil
	}
	type result struct {
		addr common.Address
		rate CoreRate
	}
	results := make(chan result, len(pools))
	count := 0
	for _, p := range pools {
		if br, ok := bridges[p.Address]; ok && br.eSpaceID == id {
			count++
			go func() { results <- result{p.Address, snap.readBridge(ctx, p, br)} }()
		}
	}
	out := make(map[common.Address]CoreRate)
	for range count {
		r := <-results
		out[r.addr] = r.rate
	}
	return out
}

type coreSnapshot struct {
	rpc   *ethrpc.Client
	epoch hexutil.Uint64
}

func (s coreSnapshot) call(ctx context.Context, to, sig string, args ...[]byte) []byte {
	msg := map[string]string{"to": to, "data": hexutil.Encode(callData(sig, args...))}
	var raw hexutil.Bytes
	if s.rpc.CallContext(ctx, &raw, "cfx_call", msg, s.epoch) != nil {
		return nil
	}
	return raw
}

func (s coreSnapshot) word(ctx context.Context, to, sig string, args ...[]byte) *big.Int {
	raw := s.call(ctx, to, sig, args...)
	if len(raw) != 32 {
		return nil
	}
	return new(big.Int).SetBytes(raw)
}

func (s coreSnapshot) matches(ctx context.Context, br bridge, sig string, want common.Address) bool {
	return bytes.Equal(s.call(ctx, br.account, sig), common.LeftPadBytes(want.Bytes(), 32))
}

func (s coreSnapshot) readNucleon(ctx context.Context, p Pool, br bridge) CoreRate {
	mapped := br.mappedAddress()
	if !s.matches(ctx, br, "eSpaceExroomAddress()", p.Address) ||
		!s.matches(ctx, br, "xCFXAddress()", p.ReceiptToken) ||
		!s.matches(ctx, br, "bridgeeSpaceAddress()", mapped) {
		return CoreRate{}
	}
	// Only the verified single upstream is known to pass through all rewards.
	// Compare the entire ABI address[] encoding (offset, length, address).
	var expected [3 * 32]byte
	expected[31], expected[63] = 32, 1
	copy(expected[len(expected)-common.AddressLength:], br.pool.Bytes())
	if !bytes.Equal(s.call(ctx, br.account, "getPoolAddress()"), expected[:]) {
		return CoreRate{}
	}
	share := s.word(ctx, br.account, "poolUserShareRatio()")
	if share == nil || share.Sign() == 0 || share.Cmp(big.NewInt(10000)) > 0 {
		return CoreRate{}
	}
	return CoreRate{
		Share:        big.NewInt(10000),
		BridgeShare:  new(big.Int).Mul(share, big.NewInt(100_000)), // basis points to billionths
		MappedBridge: mapped,
	}
}

func (s coreSnapshot) readBridge(ctx context.Context, p Pool, br bridge) CoreRate {
	upstream := func() *big.Int {
		return s.word(ctx, br.upstream, "_userShareRatio(address)", br.address.Bytes())
	}
	var rate CoreRate
	switch p.Address {
	case common.HexToAddress(nucleonPool):
		return s.readNucleon(ctx, p, br)
	case common.HexToAddress(shuiPool), common.HexToAddress(phxV2Pool):
		esp := "eSpacePoolAddr()"
		if p.Address == common.HexToAddress(shuiPool) {
			esp = "sCFXAddr()"
			rate.MappedBridge = br.mappedAddress()
		}
		if !s.matches(ctx, br, esp, p.Address) || !s.matches(ctx, br, "posPoolAddr()", br.pool) {
			return CoreRate{}
		}
		base := s.word(ctx, br.account, "RATIO_BASE()")
		if base == nil || base.Cmp(big.NewInt(1_000_000_000)) != 0 {
			return CoreRate{}
		}
		// Independent indicators must not queue behind a single slow RPC.
		var group sync.WaitGroup
		group.Go(func() { rate.Share = upstream() })
		if p.Address == common.HexToAddress(phxV2Pool) {
			group.Go(func() { rate.Hourly = s.word(ctx, br.account, "poolAPR()") })
		}
		group.Go(func() {
			if fee := s.word(ctx, br.account, "poolShareRatio()"); fee != nil {
				rate.BridgeShare = new(big.Int).Sub(base, fee)
			}
		})
		group.Wait()
	case common.HexToAddress(abcPool), common.HexToAddress(test5Pool), common.HexToAddress(test6Pool):
		if !s.matches(ctx, br, "eSpacePoolAddress()", p.Address) || !s.matches(ctx, br, "poolAddress()", br.pool) {
			return CoreRate{}
		}
		rate.Share = upstream()
		// These bridges pass all received interest to their eSpace pool.
		rate.BridgeShare = big.NewInt(1_000_000_000)
	}
	return rate
}
