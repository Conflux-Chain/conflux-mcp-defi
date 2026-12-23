package wallfreex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

type Request struct {
	ChainID int
	In, Out common.Address
	Fixed   *big.Int
	ExactIn bool
}

type Hop struct {
	In, Out, Pool common.Address
	Fee           uint32
}

type Allocation struct {
	Hops  []Hop
	Fixed *big.Int
}

var errRoute = errors.New("invalid WallFreeX routing response")
var errNoRoute = errors.New("WallFreeX routing API found no route")

func (c *Client) Candidates(ctx context.Context, req Request) ([]Allocation, error) {
	if !c.Ready(req.ChainID) {
		return nil, errors.New("WallFreeX network not verified")
	}
	if !positive(req.Fixed) {
		return nil, errRoute
	}
	id := strconv.Itoa(req.ChainID)
	direction := "exactIn"
	if !req.ExactIn {
		direction = "exactOut"
	}
	values := url.Values{"tokenInAddress": {req.In.Hex()}, "tokenOutAddress": {req.Out.Hex()}, "tokenInChainId": {id}, "tokenOutChainId": {id}, "amount": {req.Fixed.String()}, "type": {direction}}
	// Leave most of the MCP request budget for verification and local routing.
	child, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(child, http.MethodGet, c.url+"?"+values.Encode(), nil)
	if err != nil {
		return nil, errors.New("invalid WallFreeX routing endpoint")
	}
	resp, err := c.http.Do(request)
	if err != nil {
		return nil, routingError(ctx, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, errors.New("WallFreeX routing API rate limited")
	}
	const maxBody = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, routingError(ctx, err)
	}
	if len(raw) > maxBody {
		return nil, errors.New("WallFreeX routing response too large")
	}
	if resp.StatusCode != http.StatusOK {
		var msg struct{ ErrorCode string }
		if json.Unmarshal(raw, &msg) == nil && msg.ErrorCode == "NO_ROUTE" {
			return nil, errNoRoute
		}
		return nil, errors.New("WallFreeX routing API unavailable")
	}
	return decodeRoutes(raw, req)
}

func routingError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return errors.New("WallFreeX routing API timed out")
	}
	return errors.New("WallFreeX routing API unavailable")
}

type routeToken struct {
	ChainID int
	Address common.Address
}

type routePool struct {
	Type                string
	Address             common.Address
	TokenIn, TokenOut   routeToken
	Fee                 string
	AmountIn, AmountOut string
}

func positive(n *big.Int) bool { return n != nil && n.Sign() > 0 && n.BitLen() <= 256 }
func validFee(fee uint32) bool { return fee == 500 || fee == 3000 || fee == 10000 }
func decodeRoutes(raw []byte, req Request) ([]Allocation, error) {
	var data struct {
		ErrorCode string
		Route     [][]routePool
	}
	if json.Unmarshal(raw, &data) != nil {
		return nil, errRoute
	}
	if data.ErrorCode == "NO_ROUTE" {
		return nil, errNoRoute
	}
	if data.ErrorCode != "" || data.Route == nil {
		return nil, errRoute
	}
	if len(data.Route) == 0 {
		return nil, errNoRoute
	}
	var parts []Allocation
	for _, path := range data.Route {
		if len(path) == 0 {
			return nil, errRoute
		}
		amount := path[0].AmountIn
		if !req.ExactIn {
			amount = path[len(path)-1].AmountOut
		}
		if len(amount) == 0 || len(amount) > 78 || amount[0] < '1' || amount[0] > '9' {
			return nil, errRoute
		}
		fixed, ok := new(big.Int).SetString(amount, 10)
		if !ok {
			return nil, errRoute
		}
		part := Allocation{Fixed: fixed}
		for _, pool := range path {
			fee, err := strconv.ParseUint(pool.Fee, 10, 24)
			if err != nil || pool.Type != "v3-pool" || pool.TokenIn.ChainID != req.ChainID || pool.TokenOut.ChainID != req.ChainID {
				return nil, errRoute
			}
			part.Hops = append(part.Hops, Hop{In: pool.TokenIn.Address, Out: pool.TokenOut.Address, Pool: pool.Address, Fee: uint32(fee)})
		}
		parts = append(parts, part)
	}
	if !validParts(req, parts) {
		return nil, errRoute
	}
	return parts, nil
}

// Never price two legs independently when the first one changes the same pool.
func validParts(req Request, parts []Allocation) bool {
	seen := map[common.Address]bool{}
	sum := new(big.Int)
	if !positive(req.Fixed) || req.In == req.Out || req.In == (common.Address{}) {
		return false
	}
	for _, part := range parts {
		if !positive(part.Fixed) || len(part.Hops) == 0 {
			return false
		}
		sum.Add(sum, part.Fixed)
		// A WCFX cycle could spend the native balance reserved for later legs.
		// Distinct legs can share tokens, never pools.
		visited := map[common.Address]bool{req.In: true}
		prev := req.In
		for _, h := range part.Hops {
			if h.In != prev || visited[h.Out] || h.Out == (common.Address{}) || h.Pool == (common.Address{}) || seen[h.Pool] || !validFee(h.Fee) {
				return false
			}
			seen[h.Pool] = true
			visited[h.Out] = true
			prev = h.Out
		}
		if prev != req.Out {
			return false
		}
	}
	return sum.Cmp(req.Fixed) == 0
}
