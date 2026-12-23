package swappi

import (
	"context"
	"errors"
	"maps"
	"math/big"
	"slices"
	"time"

	"github.com/ethereum/go-ethereum/common"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

type Snapshot struct {
	BlockNumber uint64
	BlockHash   common.Hash
	Timestamp   uint64
	Candidates  []common.Address
	Pairs       []Pair
}

type Pair struct {
	Address, Token0, Token1 common.Address
	Reserve0, Reserve1      *big.Int
}

// Reserves returns read-only amounts in swap order. An empty pool is still present.
func (s Snapshot) Reserves(in, out common.Address) (*big.Int, *big.Int, bool) {
	for _, p := range s.Pairs {
		if in == p.Token0 && out == p.Token1 {
			return p.Reserve0, p.Reserve1, true
		}
		if in == p.Token1 && out == p.Token0 {
			return p.Reserve1, p.Reserve0, true
		}
	}
	return nil, nil, false
}

type poolKey struct {
	chainID                 int
	factory, token0, token1 common.Address
}

func pairKey(chainID int, factory, a, b common.Address) poolKey {
	if a.Cmp(b) > 0 {
		a, b = b, a
	}
	return poolKey{chainID, factory, a, b}
}

func combinations(chainID int, d Deployment, extra ...common.Address) []poolKey {
	tokens := d.Candidates
	for _, a := range extra {
		if !slices.Contains(tokens, a) {
			tokens = append(tokens, a)
		}
	}
	var keys []poolKey
	for i, a := range tokens {
		for _, b := range tokens[i+1:] {
			keys = append(keys, pairKey(chainID, d.Factory, a, b))
		}
	}
	return keys
}

func checkPairs(addresses map[poolKey]common.Address) error {
	seen := make(map[common.Address]bool, len(addresses))
	for _, addr := range addresses {
		if seen[addr] {
			return errors.New("duplicate Swappi pair address")
		}
		seen[addr] = true
	}
	return nil
}

// Refresh verifies the deployment on first use and warms only intermediate pairs.
// Once verified, a failed warm-up does not prevent on-demand discovery.
func (c *Client) Refresh(ctx context.Context, chainID int) error {
	d, err := DeploymentFor(chainID)
	if err != nil {
		return err
	}
	if c == nil || c.source == nil {
		return errors.New("Swappi RPC unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var h infrarpc.Block
	if c.ready(chainID) {
		h, err = infrarpc.LatestBlock(ctx, c.source, chainID)
	} else {
		h, err = c.verify(ctx, chainID, d)
	}
	if err != nil {
		return err
	}
	keys := combinations(chainID, d)
	found, err := c.getPairs(ctx, chainID, d, h.Hash, keys)
	if err != nil {
		return err
	}
	if err := checkPairs(found); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range keys {
		delete(c.cache, k)
	}
	maps.Copy(c.cache, found)
	return nil
}

// RunRefresh performs an immediate warm-up and retries independently per network.
// Run it in a goroutine with the process context.
func (c *Client) RunRefresh(ctx context.Context, chainID int, interval time.Duration) {
	if _, err := DeploymentFor(chainID); err != nil || interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		_ = c.Refresh(ctx, chainID)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (c *Client) validatePair(chainID int, in, out common.Address) error {
	if in == out || in == (common.Address{}) || out == (common.Address{}) {
		return errors.New("invalid Swappi token pair")
	}
	if c == nil || !c.ready(chainID) {
		return errors.New("Swappi network not verified")
	}
	return nil
}

func (c *Client) Snapshot(ctx context.Context, chainID int, in, out common.Address) (Snapshot, error) {
	if err := c.validatePair(chainID, in, out); err != nil {
		return Snapshot{}, err
	}
	h, err := infrarpc.LatestBlock(ctx, c.source, chainID)
	if err != nil {
		return Snapshot{}, err
	}
	return c.SnapshotAt(ctx, chainID, in, out, h)
}

func (c *Client) SnapshotAt(ctx context.Context, chainID int, in, out common.Address, h infrarpc.Block) (Snapshot, error) {
	d, err := DeploymentFor(chainID)
	if err != nil {
		return Snapshot{}, err
	}
	if err := c.validatePair(chainID, in, out); err != nil {
		return Snapshot{}, err
	}
	keys := combinations(chainID, d, in, out)
	pairs, err := c.readPools(ctx, chainID, d, h.Hash, keys)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{
		BlockNumber: h.Number, BlockHash: h.Hash, Timestamp: h.Timestamp,
		Candidates: d.Candidates, Pairs: pairs,
	}, nil
}

func (c *Client) readPools(ctx context.Context, chainID int, d Deployment, hash common.Hash, keys []poolKey) ([]Pair, error) {
	addresses := make(map[poolKey]common.Address, len(keys))
	var missing []poolKey
	c.mu.RLock()
	for _, k := range keys {
		if a, ok := c.cache[k]; ok {
			addresses[k] = a
		} else {
			missing = append(missing, k)
		}
	}
	c.mu.RUnlock()
	found, err := c.getPairs(ctx, chainID, d, hash, missing)
	if err != nil {
		return nil, err
	}
	maps.Copy(addresses, found)
	if err := checkPairs(addresses); err != nil {
		return nil, err
	}
	pairs := make([]Pair, 0, len(addresses))
	for _, k := range keys {
		if a, ok := addresses[k]; ok {
			pairs = append(pairs, Pair{Address: a, Token0: k.token0, Token1: k.token1})
		}
	}
	if err := c.getReserves(ctx, chainID, d, hash, pairs); err != nil {
		return nil, err
	}
	// The block may have been orphaned between discovery and reading reserves.
	if len(found) != 0 {
		c.mu.Lock()
		maps.Copy(c.cache, found)
		c.mu.Unlock()
	}
	return pairs, nil
}

// A reorg can undo deployment after discovery. Recheck affected addresses on
// the next snapshot without evicting replacements from a concurrent refresh.
func (c *Client) invalidatePairs(chainID int, factory common.Address, invalid []Pair) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range invalid {
		k := pairKey(chainID, factory, p.Token0, p.Token1)
		if c.cache[k] == p.Address {
			delete(c.cache, k)
		}
	}
}
