package service

import (
	"errors"
	"slices"
	"strings"

	"github.com/ethereum/go-ethereum/common"
)

const (
	MainnetChainID = 1030
	TestnetChainID = 71
)

type Token struct {
	Address     string `json:"address"`
	Name        string `json:"name"`
	Symbol      string `json:"symbol"`
	Decimals    uint8  `json:"decimals"`
	Description string `json:"description,omitempty"`
}

func ListWhitelistedTokens(chainID int) ([]Token, error) {
	switch chainID {
	case MainnetChainID:
		return slices.Clone(mainnetTokens), nil
	case TestnetChainID:
		return slices.Clone(testnetTokens), nil
	default:
		return nil, errors.New("unsupported chainId")
	}
}

func isWhitelistedToken(chainID int, token common.Address) bool {
	tokens, _ := ListWhitelistedTokens(chainID)
	address := token.Hex()
	return slices.ContainsFunc(tokens, func(t Token) bool {
		return strings.EqualFold(t.Address, address)
	})
}
