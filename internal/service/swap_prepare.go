package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
)

type SwapPreparation struct {
	SwapQuoteResult
	Status            string                `json:"status"`
	From              string                `json:"from"`
	SlippageBps       int                   `json:"slippageBps"`
	CurrentAllowance  string                `json:"currentAllowance,omitempty"`
	RequiredAllowance string                `json:"requiredAllowance,omitempty"`
	ApprovalArgs      *SwapApprovalArgs     `json:"approvalArgs,omitempty"`
	AmountIn          string                `json:"amountIn,omitempty"`
	AmountOut         string                `json:"amountOut,omitempty"`
	AmountOutMin      string                `json:"amountOutMin,omitempty"`
	AmountInMax       string                `json:"amountInMax,omitempty"`
	Deadline          uint64                `json:"deadline,omitempty"`
	BalanceCheck      *TransferBalanceCheck `json:"balanceCheck,omitempty"`
	FeeEstimate       *TransferFeeEstimate  `json:"feeEstimate,omitempty"`
	WalletRequest     *WalletRequest        `json:"walletRequest,omitempty"`
}

type SwapApprovalArgs struct {
	ChainID int    `json:"chainId"`
	Owner   string `json:"owner"`
	Token   string `json:"token"`
	Spender string `json:"spender"`
	Amount  string `json:"amount"`
}

func (s *SwapService) PrepareSwap(ctx context.Context, chainID int, from common.Address, quote SwapQuote, slippageBps int) (SwapPreparation, error) {
	d, err := swappi.DeploymentFor(chainID)
	if err != nil {
		return SwapPreparation{}, err
	}
	if from == (common.Address{}) {
		return SwapPreparation{}, errors.New("from must be a nonzero address")
	}
	if quote.ChainID != chainID || quote.DEX != "swappi" {
		return SwapPreparation{}, errors.New("quote must be from Swappi on the selected chainId")
	}
	if slippageBps < 0 || slippageBps > 5000 {
		return SwapPreparation{}, errors.New("slippageBps must be between 0 and 5000")
	}
	req, prior, err := quote.request(d)
	if err != nil {
		return SwapPreparation{}, err
	}
	fresh, err := s.QuoteSwap(ctx, req)
	if err != nil {
		return SwapPreparation{}, err
	}
	out := SwapPreparation{SwapQuoteResult: fresh, From: from.Hex(), SlippageBps: slippageBps}
	switch {
	case slippageBps < 5:
		out.Warnings = append(out.Warnings, SwapWarning{Type: "low_slippage", Message: "This low slippage tolerance makes the swap more likely to fail."})
	case slippageBps > 100:
		out.Warnings = append(out.Warnings, SwapWarning{Type: "high_slippage", Message: "This high slippage tolerance increases the risk of front-running."})
	}
	quoted := swapAmount(fresh.Quote.QuotedAmount)
	if quoted == nil {
		return SwapPreparation{}, errors.New("invalid Swappi quote, request a new quote")
	}
	if prior.Cmp(quoted) != 0 {
		out.Status = "quote_updated"
		return out, nil
	}

	// The quote is unchanged in minimum units. The latest route can still differ.
	exactIn := req.AmountIn != nil
	limit, err := swapLimit(quoted, slippageBps, exactIn)
	if err != nil {
		return SwapPreparation{}, err
	}
	fixed, payment := req.AmountIn, req.AmountIn
	if !exactIn {
		fixed, payment = req.AmountOut, limit
	}
	check := &TransferBalanceCheck{}
	if req.TokenIn != "CFX" {
		if err := s.checkSwapToken(ctx, from, d.Router, payment, &out, check); err != nil {
			return SwapPreparation{}, err
		}
		if out.ApprovalArgs != nil {
			out.Status = "approval_required"
			return out, nil
		}
	}

	const lifetime = 1800
	if fresh.QuotedAt > math.MaxUint64-lifetime {
		return SwapPreparation{}, errors.New("invalid Swappi deadline")
	}
	out.Deadline = fresh.QuotedAt + lifetime
	if exactIn {
		out.AmountIn, out.AmountOut = fixed.String(), fresh.Quote.QuotedAmount
		out.AmountOutMin = limit.String()
	} else {
		out.AmountIn, out.AmountOut = fresh.Quote.QuotedAmount, fixed.String()
		out.AmountInMax = limit.String()
	}
	swap := swappi.RouterSwap{
		NativeIn: req.TokenIn == "CFX", NativeOut: req.TokenOut == "CFX", ExactIn: exactIn,
		Fixed: fixed, Limit: limit, Recipient: from, Deadline: out.Deadline,
	}
	for _, token := range fresh.Quote.Path {
		swap.Path = append(swap.Path, common.HexToAddress(token))
	}
	data, err := swap.Encode()
	if err != nil {
		return SwapPreparation{}, errors.New("cannot encode Swappi swap")
	}
	tx := evmTransaction{From: from.Hex(), To: d.Router.Hex(), Data: hexutil.Encode(data)}
	value := new(big.Int)
	if swap.NativeIn {
		value = payment
		tx.Value = quantityHex(value)
	}
	out.FeeEstimate, err = s.checkSwapFee(ctx, chainID, tx, value, check)
	if err != nil {
		return SwapPreparation{}, err
	}
	if err := ctx.Err(); err != nil {
		return SwapPreparation{}, err
	}
	if uint64(time.Now().Unix()) >= out.Deadline {
		return SwapPreparation{}, errors.New("Swappi transaction expired, prepare the swap again")
	}
	out.BalanceCheck = check
	out.Status = "ready"
	out.WalletRequest = &WalletRequest{Method: "eth_sendTransaction", Params: []WalletTransaction{WalletTransaction(tx)}}
	return out, nil
}

// Validate the returned quote's shape, but never use its path or block for execution.
func (q SwapQuote) request(d swappi.Deployment) (SwapQuoteRequest, *big.Int, error) {
	req := SwapQuoteRequest{ChainID: q.ChainID, TokenIn: q.TokenIn, TokenOut: q.TokenOut}
	if (q.AmountIn == "") == (q.AmountOut == "") {
		return req, nil, errors.New("quote must specify exactly one of amountIn or amountOut")
	}
	if q.AmountIn != "" {
		req.AmountIn = swapAmount(q.AmountIn)
	} else {
		req.AmountOut = swapAmount(q.AmountOut)
	}
	quoted := swapAmount(q.QuotedAmount)
	if req.AmountIn == nil && req.AmountOut == nil || quoted == nil {
		return req, nil, errors.New("quote amounts must be positive uint256 decimal integers")
	}
	var hash common.Hash
	if _, err := strconv.ParseUint(q.BlockNumber, 10, 64); err != nil || hash.UnmarshalText([]byte(q.BlockHash)) != nil || hash == (common.Hash{}) {
		return req, nil, errors.New("invalid quote block number or hash")
	}
	if len(q.Path) < 2 || len(q.Path) > 4 {
		return req, nil, errors.New("invalid quote path length")
	}
	var path []common.Address
	for _, token := range q.Path {
		a := swapToken(token, d.WCFX)
		if token == "CFX" || a == (common.Address{}) || slices.Contains(path, a) {
			return req, nil, errors.New("invalid quote path, request a new quote")
		}
		path = append(path, a)
	}
	if path[0] != swapToken(q.TokenIn, d.WCFX) || path[len(path)-1] != swapToken(q.TokenOut, d.WCFX) {
		return req, nil, errors.New("quote path must match tokenIn and tokenOut")
	}
	for _, mid := range path[1 : len(path)-1] {
		if !slices.Contains(d.Candidates, mid) {
			return req, nil, errors.New("invalid quote path for this chainId")
		}
	}
	return req, quoted, nil
}

func swapAmount(text string) *big.Int {
	text = strings.TrimLeft(text, "0")
	if len(text) == 0 || len(text) > 78 || text[0] < '1' || text[0] > '9' {
		return nil
	}
	n, ok := new(big.Int).SetString(text, 10)
	if !ok || n.BitLen() > 256 {
		return nil
	}
	return n
}

// Round in the user's favor: ceil the minimum output, floor the maximum input.
func swapLimit(quoted *big.Int, bps int, exactIn bool) (*big.Int, error) {
	if quoted == nil || quoted.Sign() <= 0 || quoted.BitLen() > 256 || bps < 0 || bps > 5000 {
		return nil, errors.New("invalid quoted amount or slippageBps")
	}
	if exactIn {
		bps = -bps
	}
	n := new(big.Int).Mul(quoted, big.NewInt(int64(10000+bps)))
	if exactIn {
		n.Add(n, big.NewInt(9999))
	}
	n.Quo(n, big.NewInt(10000))
	if n.BitLen() > 256 {
		return nil, errors.New("maximum swap input exceeds uint256")
	}
	return n, nil
}

func (s *SwapService) checkSwapToken(ctx context.Context, from, router common.Address, payment *big.Int, out *SwapPreparation, check *TransferBalanceCheck) error {
	token := common.HexToAddress(out.Quote.TokenIn)
	balance, err := erc20Balance(ctx, s.source, out.ChainID, token, from)
	if err != nil {
		return err
	}
	if balance.BitLen() > 256 {
		return errors.New("invalid ERC-20 balance")
	}
	if balance.Cmp(payment) < 0 {
		return fmt.Errorf("insufficient ERC-20 balance for %s, short by %s minimum units", token.Hex(), new(big.Int).Sub(payment, balance))
	}
	check.TokenBalance, check.TokenRequired = balance.String(), payment.String()
	got, err := NewApprovalService(s.source).GetERC20Allowance(ctx, out.ChainID, from, token, router)
	if err != nil {
		return err
	}
	allowance, ok := new(big.Int).SetString(got.Allowance, 10)
	if !ok || allowance.BitLen() > 256 {
		return errors.New("invalid ERC-20 allowance")
	}
	out.CurrentAllowance, out.RequiredAllowance = got.Allowance, payment.String()
	if allowance.Cmp(payment) < 0 {
		out.ApprovalArgs = &SwapApprovalArgs{
			ChainID: got.ChainID, Owner: got.Owner, Token: got.Token, Spender: got.Spender, Amount: payment.String(),
		}
	}
	return nil
}

func (s *SwapService) checkSwapFee(ctx context.Context, chainID int, tx evmTransaction, value *big.Int, check *TransferBalanceCheck) (*TransferFeeEstimate, error) {
	balance, err := nativeBalance(ctx, s.source, chainID, common.HexToAddress(tx.From))
	if err != nil {
		return nil, err
	}
	if balance.BitLen() > 256 {
		return nil, errors.New("invalid CFX balance")
	}
	if balance.Cmp(value) < 0 {
		return nil, fmt.Errorf("insufficient CFX balance for swap, short by %s Drip", new(big.Int).Sub(value, balance))
	}
	gas, price, fee, err := estimateFee(ctx, s.source, chainID, tx)
	if errors.Is(err, errCannotEstimateGas) {
		return nil, errors.New("cannot estimate gas for this swap, check the balance and request a fresh quote")
	}
	if err != nil {
		return nil, err
	}
	if price.Sign() <= 0 || price.BitLen() > 256 {
		return nil, errors.New("invalid Swappi gas price")
	}
	if gas.Sign() == 0 || gas.BitLen() > 256 || fee.BitLen() > 256 {
		return nil, errors.New("invalid Swappi gas estimate")
	}
	required := new(big.Int).Add(value, fee)
	if balance.Cmp(required) < 0 {
		return nil, fmt.Errorf("insufficient CFX balance including network fee, short by %s Drip", new(big.Int).Sub(required, balance))
	}
	check.Balance, check.Required, check.Sufficient = balance.String(), required.String(), true
	return &TransferFeeEstimate{Gas: gas.String(), GasPrice: price.String(), ReservedFee: fee.String()}, nil
}
