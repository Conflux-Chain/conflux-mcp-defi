package service

import (
	"context"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

type PoSService struct {
	source rpc.Caller
	pools  *pospool.Client
	core   *pospool.CoreClient
}

func NewPoSService(source rpc.Caller, core *pospool.CoreClient) *PoSService {
	return &PoSService{source: source, pools: pospool.NewClient(source), core: core}
}

type PoolList struct {
	ChainID int        `json:"chainId"`
	Pools   []PoolInfo `json:"pools"`
}

type PoolInfo struct {
	Pool              string            `json:"pool"`
	Name              string            `json:"name"`
	Type              string            `json:"type"`
	SupportsPositions bool              `json:"supportsPositions"`
	SupportedActions  []string          `json:"supportedActions"`
	ReceiptToken      *PoolReceiptToken `json:"receiptToken,omitempty"`
	AnnualizedRate    AnnualizedRate    `json:"annualizedRate"`
	ServiceFeePercent *string           `json:"serviceFeePercent"`
}

type PoolReceiptToken struct {
	Address  string `json:"address"`
	Symbol   string `json:"symbol"`
	Decimals uint8  `json:"decimals"`
}

func (s *PoSService) ListPoSPools(ctx context.Context, chainID int) (PoolList, error) {
	pools, err := pospool.Pools(chainID)
	if err != nil {
		return PoolList{}, err
	}
	out := PoolList{ChainID: chainID}
	// Limit optional rate sources independently of the overall tool deadline.
	child, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	coreCh := make(chan map[common.Address]pospool.CoreRate, 1)
	go func() { coreCh <- s.core.Rates(child, chainID, pools) }()
	es := s.pools.Rates(child, chainID, pools)
	core := <-coreCh
	if ctx.Err() != nil {
		return PoolList{}, ctx.Err()
	}
	for _, p := range pools {
		info := PoolInfo{Pool: p.Address.Hex(), Name: p.Name, Type: p.Type, SupportedActions: []string{}}
		if p.Type == pospool.Standard {
			info.SupportsPositions = true
			info.SupportedActions = []string{"stake", "unstake", "withdraw_principal", "claim_rewards"}
		} else {
			info.ReceiptToken = &PoolReceiptToken{Address: p.ReceiptToken.Hex(), Symbol: p.Symbol, Decimals: p.Decimals}
		}
		info.AnnualizedRate, info.ServiceFeePercent = posPoolRate(p, es[p.Address], core[p.Address])
		out.Pools = append(out.Pools, info)
	}
	return out, nil
}
