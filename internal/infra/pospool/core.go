package pospool

import (
	"context"
	"math/big"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethrpc "github.com/ethereum/go-ethereum/rpc"
)

// CoreClient is only used for public metadata on mainnet. It has no wallet input.
type CoreClient struct{ rpc *ethrpc.Client }

func NewCoreClient(url string) (*CoreClient, error) {
	c, err := ethrpc.DialHTTP(url)
	if err != nil {
		return nil, err
	}
	return &CoreClient{rpc: c}, nil
}

func (c *CoreClient) Close() {
	if c != nil && c.rpc != nil {
		c.rpc.Close()
	}
}

// Share in basis points, remaining bridge share and hourly return in billionths.
type CoreRate struct{ Share, BridgeShare, Hourly *big.Int }

type bridge struct {
	account, upstream string
	address, pool     common.Address
	compound          bool
}

// Public deployments and the corresponding hex addresses for ABI parameters.
// Read back both endpoints at the same epoch before trusting any value.
var bridges = map[common.Address]bridge{
	common.HexToAddress("0x3cbc6f7d406fe9701573fe6ddf28f4f17b5d46a3"): {
		account: "cfx:acd5vy3w9869y79ubh9k1u3x0v50rru6gjukajwhhs", address: common.HexToAddress("0x87b8d332ffb9fa77f009fe9bc333b47766b61c32"),
		upstream: "cfx:acdj1y1r00mzvuw9s831rj1t5amst2405jv582syu0", pool: common.HexToAddress("0x868bd2edb59558c25f77b376a2efd814e7e356da")},
	common.HexToAddress("0xb6eb7aa86f3886b6edc0fc1c826221b1fb26e437"): {
		account: "cfx:acg6p471g28e3trdd0bsnwrj7ey1be36e2d3y69xdt", address: common.HexToAddress("0x8dc66bb7363c4cbda31d82e5c9a8e92970933c26"),
		upstream: "cfx:accpx9uxky39pg1hzav757vdej95w1kbcp13d0hvm7", pool: common.HexToAddress("0x84c9fe134d33f61ae7a823ddf623223fb95d2113")},
	common.HexToAddress("0xa11ad495c3bf53c19368313a894ba49bc26e7f92"): {
		account: "cfx:acczppb3z0dwnv1jcm5zbzxg9m6z1rjmueb8rajsb0", address: common.HexToAddress("0x85563039ad8725c6e812b750d666fab95bb50a81"),
		upstream: "cfx:acdj1y1r00mzvuw9s831rj1t5amst2405jv582syu0", pool: common.HexToAddress("0x868bd2edb59558c25f77b376a2efd814e7e356da"), compound: true},
}

func (c *CoreClient) Rates(ctx context.Context, id int, pools []Pool) map[common.Address]CoreRate {
	if id != 1030 || c == nil || c.rpc == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var status struct {
		ChainID hexutil.Uint64 `json:"chainId"`
	}
	var epoch hexutil.Uint64
	if c.rpc.CallContext(ctx, &status, "cfx_getStatus") != nil || status.ChainID != 1029 || c.rpc.CallContext(ctx, &epoch, "cfx_epochNumber", "latest_state") != nil || epoch == 0 {
		return nil
	}
	type result struct {
		addr common.Address
		rate CoreRate
	}
	results := make(chan result, len(pools))
	count := 0
	for _, p := range pools {
		if br, ok := bridges[p.Address]; ok {
			count++
			go func() { results <- result{p.Address, c.readBridge(ctx, epoch, p.Address, br)} }()
		}
	}
	out := make(map[common.Address]CoreRate)
	for range count {
		r := <-results
		out[r.addr] = r.rate
	}
	return out
}

func (c *CoreClient) readBridge(ctx context.Context, epoch hexutil.Uint64, target common.Address, br bridge) CoreRate {
	read := func(to, sig string, args ...[]byte) *big.Int {
		msg := map[string]string{"to": to, "data": hexutil.Encode(callData(sig, args...))}
		var raw hexutil.Bytes
		if c.rpc.CallContext(ctx, &raw, "cfx_call", msg, epoch) != nil || len(raw) != 32 {
			return nil
		}
		return new(big.Int).SetBytes(raw)
	}
	esp, core := "eSpacePoolAddress()", "poolAddress()"
	if br.compound {
		esp, core = "eSpacePoolAddr()", "posPoolAddr()"
	}
	matches := func(sig string, want common.Address) bool {
		addr := read(br.account, sig)
		return addr != nil && addr.Cmp(new(big.Int).SetBytes(want.Bytes())) == 0
	}
	if !matches(esp, target) || !matches(core, br.pool) {
		return CoreRate{}
	}
	var rate CoreRate
	if br.compound {
		base := read(br.account, "RATIO_BASE()")
		if base == nil || base.Cmp(big.NewInt(1_000_000_000)) != 0 {
			return CoreRate{}
		}
		// Independent indicators must not queue behind a single slow RPC.
		var group sync.WaitGroup
		group.Go(func() { rate.Share = read(br.upstream, "_userShareRatio(address)", br.address.Bytes()) })
		group.Go(func() { rate.Hourly = read(br.account, "poolAPR()") })
		group.Go(func() {
			if fee := read(br.account, "poolShareRatio()"); fee != nil {
				rate.BridgeShare = new(big.Int).Sub(base, fee)
			}
		})
		group.Wait()
		return rate
	}
	rate.Share = read(br.upstream, "_userShareRatio(address)", br.address.Bytes())
	if target == common.HexToAddress("0xb6eb7aa86f3886b6edc0fc1c826221b1fb26e437") {
		// ABC passes all interest through. PHX V1's bridge split is unverified.
		rate.BridgeShare = big.NewInt(1_000_000_000)
	}
	return rate
}
