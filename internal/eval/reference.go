package eval

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
)

//go:embed cases/reference.json
var publicDocs []byte

type referenceToken struct {
	Address  string `json:"address"`
	Name     string `json:"name"`
	Symbol   string `json:"symbol"`
	Decimals uint8  `json:"decimals"`
}

type methodInfo struct {
	Name    string   `json:"name"`
	Inputs  []string `json:"inputs"`
	Outputs []string `json:"outputs"`
}

type references struct {
	Version  string
	Rules    map[string]string
	Networks map[int]struct {
		Tokens  []referenceToken
		Bridges json.RawMessage
	}
	ABI []methodInfo
}

var docs = func() references {
	var d references
	if err := json.Unmarshal(publicDocs, &d); err != nil {
		panic(err)
	}
	return d
}()

type lookupInput struct {
	ChainID int    `json:"chainId"`
	Topic   string `json:"topic" jsonschema:"tokens, abi, rpc, transfer, pos, swap, swappi, wallfreex or history"`
	Query   string `json:"query,omitempty" jsonschema:"Exact token symbol or address, or ABI method name. Omit for all entries in the topic."`
}

var symbolQuery = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

func lookup(r *Reader, in lookupInput) (any, error) {
	network, ok := docs.Networks[in.ChainID]
	if !ok || in.ChainID != r.s.chainID {
		return nil, ErrUnsupported
	}
	out := map[string]any{"chainId": in.ChainID, "version": docs.Version, "topic": in.Topic}
	if in.Topic == "tokens" {
		if in.Query != "" && !symbolQuery.MatchString(in.Query) && !(strings.HasPrefix(in.Query, "0x") && common.IsHexAddress(in.Query)) {
			return nil, errArgs
		}
		tokens := []referenceToken{}
		for _, v := range network.Tokens {
			if in.Query == "" || strings.EqualFold(in.Query, v.Symbol) || strings.EqualFold(in.Query, v.Address) {
				tokens = append(tokens, v)
			}
		}
		out["tokens"] = tokens
		return out, nil
	}
	if in.Topic == "abi" {
		methods := []methodInfo{}
		for _, m := range docs.ABI {
			if in.Query == "" || m.Name == in.Query {
				methods = append(methods, m)
			}
		}
		if len(methods) == 0 {
			return nil, errArgs
		}
		out["methods"] = methods
		return out, nil
	}
	rule, ok := docs.Rules[in.Topic]
	if !ok || in.Query != "" {
		return nil, errArgs
	}
	out["rules"] = rule
	switch in.Topic {
	case "pos":
		pools, err := pospool.Pools(in.ChainID)
		if err != nil {
			return nil, err
		}
		var entries []map[string]string
		for _, p := range pools {
			entries = append(entries, map[string]string{"name": p.Name, "address": lower(p.Address), "type": p.Type})
		}
		out["pools"], out["bridges"], out["multicall3"] = entries, network.Bridges, multicall
	case "swappi":
		d, err := swappi.DeploymentFor(in.ChainID)
		if err != nil {
			return nil, err
		}
		out["router"], out["factory"], out["wcfx"], out["candidates"] = lower(d.Router), lower(d.Factory), lower(d.WCFX), d.Candidates
	case "wallfreex":
		d, err := wallfreex.DeploymentFor(in.ChainID)
		if err != nil {
			return nil, err
		}
		out["router"], out["factory"], out["wcfx"], out["quoter"] = lower(d.Router), lower(d.Factory), lower(d.WCFX), lower(d.Quoter)
	}
	return out, nil
}
