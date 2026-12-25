package eval

import (
	"math/big"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
)

func lower(a common.Address) string { return strings.ToLower(a.Hex()) }

func (b *builder) dex() {
	sw, _ := swappi.DeploymentFor(b.chainID)
	wall, _ := wallfreex.DeploymentFor(b.chainID)
	for _, a := range []common.Address{sw.Multicall3, sw.Factory, sw.Router, sw.WCFX, wall.Factory, wall.Router, wall.Quoter} {
		b.code(lower(a))
	}
	b.view("espace", lower(sw.Router), calldata("factory()"), pack(sw.Factory))
	b.view("espace", lower(sw.Router), calldata("WETH()"), pack(sw.WCFX))
	for _, a := range []common.Address{wall.Router, wall.Quoter} {
		b.view("espace", lower(a), calldata("factory()"), pack(wall.Factory))
		b.view("espace", lower(a), calldata("WETH9()"), pack(wall.WCFX))
	}

	// The simulated markets contain only the listed pools. Factory lookups
	// during warm-up must still cover all candidate pairs, in either order.
	v2, v3 := b.data.Swappi, b.data.WallFreeX
	token := common.HexToAddress(b.data.Token.Address)
	if v2.Pair != "" && v2.TokenIn != lower(sw.WCFX) {
		token = common.HexToAddress(v2.TokenIn)
	}
	if v2.Pair != "" && v2.TokenIn == lower(sw.WCFX) && b.input.Quote != nil {
		token = common.HexToAddress(b.input.Quote.TokenOut)
	}
	for _, a := range sw.Candidates {
		for _, z := range sw.Candidates {
			if a == z {
				continue
			}
			traded := a == token && z == sw.WCFX || a == sw.WCFX && z == token
			var pair common.Address
			if traded && v2.Pair != "" {
				pair = common.HexToAddress(v2.Pair)
			}
			b.view("espace", lower(sw.Factory), calldata("getPair(address,address)", a, z), pack(pair))
			if v3.Pool == "" {
				continue
			}
			for _, fee := range []uint32{500, 3000, 10000} {
				var pool common.Address
				if traded && fee == v3.Fee {
					pool = common.HexToAddress(v3.Pool)
				}
				b.view("espace", lower(wall.Factory), calldata("getPool(address,address,uint24)", a, z, big.NewInt(int64(fee))), pack(pool))
			}
		}
	}
	if v2.Pair != "" {
		b.code(v2.Pair)
		b.view("espace", v2.Pair, calldata("getReserves()"), pack(b.numberOf(v2.ReserveWCFX), b.numberOf(v2.ReserveUSDT), new(big.Int)))
		path := []common.Address{token, sw.WCFX}
		if v2.TokenIn == lower(sw.WCFX) {
			path[0], path[1] = path[1], path[0]
		}
		amount := b.numberOf(v2.AmountIn)
		b.view("espace", lower(sw.Router), calldata("getAmountsOut(uint256,address[])", amount, path), pack([]*big.Int{amount, b.numberOf(v2.RouterAmountOut)}))
	}
	if v3.Pool != "" {
		b.wallRoute(wall, token)
	}
}

func (b *builder) wallRoute(wall wallfreex.Deployment, token common.Address) {
	d := b.data.WallFreeX
	b.code(d.Pool)
	zero := new(big.Int)
	b.view("espace", d.Pool, calldata("slot0()"), pack(b.numberOf(d.SqrtPriceX96), zero, zero, zero, zero, zero, true))
	path := func(in, out common.Address) []byte {
		buf := append(in.Bytes(), byte(d.Fee>>16), byte(d.Fee>>8), byte(d.Fee))
		return append(buf, out.Bytes()...)
	}
	input, output := b.numberOf(d.AmountIn), b.numberOf(d.QuoterAmountOut)
	b.view("espace", lower(wall.Quoter), calldata("quoteExactInput(bytes,uint256)", path(token, wall.WCFX), input), pack(output))
	b.view("espace", lower(wall.Quoter), calldata("quoteExactOutput(bytes,uint256)", path(wall.WCFX, token), output), pack(b.numberOf(d.ReverseAmountIn)))
	id := strconv.Itoa(b.chainID)
	params := map[string]string{"tokenInChainId": id, "tokenOutChainId": id, "tokenInAddress": lower(token), "tokenOutAddress": lower(wall.WCFX), "amount": d.AmountIn, "type": "exactIn"}
	hop := map[string]any{
		"type": "v3-pool", "address": d.Pool, "fee": strconv.Itoa(int(d.Fee)),
		"amountIn": d.AmountIn, "amountOut": d.QuoterAmountOut,
		"tokenIn":  map[string]any{"chainId": b.chainID, "address": token},
		"tokenOut": map[string]any{"chainId": b.chainID, "address": wall.WCFX},
	}
	b.put("wallfreex", "quote", map[string]any{"route": [][]any{{hop}}}, params)
}
