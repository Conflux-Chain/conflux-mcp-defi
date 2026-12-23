package rpc

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/ethereum/go-ethereum/ethclient"
	ethrpc "github.com/ethereum/go-ethereum/rpc"
)

const (
	mainnetChainID = 1030
	testnetChainID = 71
)

// Caller performs a read-only JSON-RPC call on a selected eSpace network.
type Caller interface {
	Call(ctx context.Context, chainID int, method string, result any, args ...any) error
}

// RevertError keeps the contract's return data separate from public error text.
type RevertError struct{ Data []byte }

func (*RevertError) Error() string { return "contract reverted" }

type Client struct {
	mainnet *ethrpc.Client
	testnet *ethrpc.Client
}

func NewClient(mainnetURL, testnetURL string, httpClient *http.Client) (*Client, error) {
	if strings.TrimSpace(mainnetURL) == "" || strings.TrimSpace(testnetURL) == "" {
		return nil, errors.New("RPC endpoint cannot be empty")
	}
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	mainnet, err := ethrpc.DialHTTPWithClient(mainnetURL, httpClient)
	if err != nil {
		return nil, errors.New("invalid mainnet RPC endpoint")
	}
	testnet, err := ethrpc.DialHTTPWithClient(testnetURL, httpClient)
	if err != nil {
		mainnet.Close()
		return nil, errors.New("invalid testnet RPC endpoint")
	}
	return &Client{mainnet: mainnet, testnet: testnet}, nil
}

func (c *Client) Call(ctx context.Context, chainID int, method string, result any, args ...any) error {
	client, err := c.client(chainID)
	if err != nil {
		return err
	}
	if err := client.CallContext(ctx, result, method, args...); err != nil {
		if errors.Is(err, context.Canceled) {
			return context.Canceled
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return context.DeadlineExceeded
		}
		if method == "eth_estimateGas" || method == "eth_call" {
			if data, ok := ethclient.RevertErrorData(err); ok {
				return &RevertError{Data: data}
			}
		}
		return errors.New("RPC call failed")
	}
	return nil
}

func (c *Client) client(chainID int) (*ethrpc.Client, error) {
	switch chainID {
	case mainnetChainID:
		if c.mainnet == nil {
			return nil, errors.New("RPC mainnet client is unavailable")
		}
		return c.mainnet, nil
	case testnetChainID:
		if c.testnet == nil {
			return nil, errors.New("RPC testnet client is unavailable")
		}
		return c.testnet, nil
	default:
		return nil, errors.New("unsupported chainId")
	}
}

func (c *Client) Close() {
	if c == nil {
		return
	}
	if c.mainnet != nil {
		c.mainnet.Close()
	}
	if c.testnet != nil {
		c.testnet.Close()
	}
}
