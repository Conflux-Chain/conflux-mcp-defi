package main

import (
	"errors"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

type serverConfig struct {
	CoreRPCMainnetURL string
	CoreRPCTestnetURL string
	WallFreeXQuoteURL string
	ListenAddress     string
	ScanMainnetURL    string
	ScanTestnetURL    string
	RPCMainnetURL     string
	RPCTestnetURL     string
}

func loadConfig() (serverConfig, error) {
	file, err := godotenv.Read(".env")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return serverConfig{}, errors.New("cannot read or parse .env")
	}
	addr, err := configValue(file, "DEFI_MCP_ADDR", "127.0.0.1:37001")
	if err != nil {
		return serverConfig{}, err
	}
	if err := validateListenAddress(addr); err != nil {
		return serverConfig{}, err
	}
	mainnet, err := configValue(file, "DEFI_MCP_SCAN_MAINNET_URL", "https://evmapi.confluxscan.org")
	if err != nil {
		return serverConfig{}, err
	}
	if err := validateHTTPURL("DEFI_MCP_SCAN_MAINNET_URL", mainnet); err != nil {
		return serverConfig{}, err
	}
	testnet, err := configValue(file, "DEFI_MCP_SCAN_TESTNET_URL", "https://evmapi-testnet.confluxscan.org")
	if err != nil {
		return serverConfig{}, err
	}
	if err := validateHTTPURL("DEFI_MCP_SCAN_TESTNET_URL", testnet); err != nil {
		return serverConfig{}, err
	}
	rpcMainnet, err := configValue(file, "DEFI_MCP_RPC_MAINNET_URL", "https://evm.confluxrpc.com")
	if err != nil {
		return serverConfig{}, err
	}
	if err := validateHTTPURL("DEFI_MCP_RPC_MAINNET_URL", rpcMainnet); err != nil {
		return serverConfig{}, err
	}
	rpcTestnet, err := configValue(file, "DEFI_MCP_RPC_TESTNET_URL", "https://evmtestnet.confluxrpc.com")
	if err != nil {
		return serverConfig{}, err
	}
	if err := validateHTTPURL("DEFI_MCP_RPC_TESTNET_URL", rpcTestnet); err != nil {
		return serverConfig{}, err
	}
	const coreKey = "DEFI_MCP_CORE_RPC_MAINNET_URL"
	coreURL, err := configValue(file, coreKey, "https://main.confluxrpc.com")
	if err != nil {
		return serverConfig{}, err
	}
	if err := validateHTTPURL(coreKey, coreURL); err != nil {
		return serverConfig{}, err
	}
	const coreTestKey = "DEFI_MCP_CORE_RPC_TESTNET_URL"
	coreTestURL, err := configValue(file, coreTestKey, "https://test.confluxrpc.com")
	if err != nil {
		return serverConfig{}, err
	}
	if err := validateHTTPURL(coreTestKey, coreTestURL); err != nil {
		return serverConfig{}, err
	}
	const key = "DEFI_MCP_WALLFREEX_QUOTE_URL"
	quoteURL, err := configValue(file, key, "https://cdnqxybj18.execute-api.ap-southeast-1.amazonaws.com/prod/quote")
	if err != nil {
		return serverConfig{}, err
	}
	if err := validateHTTPURL(key, quoteURL); err != nil {
		return serverConfig{}, err
	}
	return serverConfig{
		CoreRPCMainnetURL: coreURL,
		CoreRPCTestnetURL: coreTestURL,
		WallFreeXQuoteURL: quoteURL,
		ListenAddress:     addr,
		ScanMainnetURL:    mainnet,
		ScanTestnetURL:    testnet,
		RPCMainnetURL:     rpcMainnet,
		RPCTestnetURL:     rpcTestnet,
	}, nil
}

func listenAddress() (string, error) {
	cfg, err := loadConfig()
	if err != nil {
		return "", err
	}
	return cfg.ListenAddress, nil
}

func configValue(file map[string]string, key, fallback string) (string, error) {
	if value, ok := os.LookupEnv(key); ok {
		if strings.TrimSpace(value) == "" {
			return "", errors.New(key + " cannot be empty")
		}
		return value, nil
	}
	if value, ok := file[key]; ok {
		if strings.TrimSpace(value) == "" {
			return "", errors.New(key + " cannot be empty")
		}
		return value, nil
	}
	return fallback, nil
}

func validateListenAddress(addr string) error {
	const key = "DEFI_MCP_ADDR"
	_, port, err := net.SplitHostPort(addr)
	n, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || n == 0 {
		return errors.New(key + " must be a host:port with port 1-65535")
	}
	return nil
}

func validateHTTPURL(key, value string) error {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New(key + " must be an http(s) URL")
	}
	return nil
}
