package service

import (
	"errors"
	"slices"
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
