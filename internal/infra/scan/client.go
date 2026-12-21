package scan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	mainnetChainID = 1030
	testnetChainID = 71
	pageSize       = 100
	maxSkip        = 10000
	infoBatchSize  = 30
	maxResponse    = 4 << 20
)

type AccountToken struct {
	Contract       string `json:"contract,omitempty"`
	Type           string `json:"type"`
	Amount         string `json:"amount"`
	Name           string `json:"name"`
	Symbol         string `json:"symbol"`
	Decimals       uint8  `json:"decimals"`
	PriceInUSDT    string `json:"priceInUSDT,omitempty"`
	PriceSource    string `json:"priceSource,omitempty"`
	PriceUpdatedAt string `json:"priceUpdatedAt,omitempty"`
	QuoteURL       string `json:"quoteUrl,omitempty"`
}

type TokenInfo struct {
	Contract       string `json:"contract"`
	Name           string `json:"name"`
	Symbol         string `json:"symbol"`
	Decimals       uint8  `json:"decimals"`
	Type           string `json:"type"`
	PriceInUSDT    string `json:"priceInUSDT,omitempty"`
	PriceSource    string `json:"priceSource,omitempty"`
	PriceUpdatedAt string `json:"priceUpdatedAt,omitempty"`
	Error          string `json:"error,omitempty"`
}

type AssetSource interface {
	ListAccountTokens(ctx context.Context, chainID int, account string) ([]AccountToken, error)
	GetTokenInfos(ctx context.Context, chainID int, contracts []string) ([]TokenInfo, error)
}

type Client struct {
	mainnetURL string
	testnetURL string
	httpClient *http.Client
}

func NewClient(mainnetURL, testnetURL string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{mainnetURL: strings.TrimRight(mainnetURL, "/"), testnetURL: strings.TrimRight(testnetURL, "/"), httpClient: httpClient}
}

func (c *Client) ListAccountTokens(ctx context.Context, chainID int, account string) ([]AccountToken, error) {
	base, err := c.baseURL(chainID)
	if err != nil {
		return nil, err
	}
	var all []AccountToken
	for skip := 0; ; skip += pageSize {
		if skip > maxSkip {
			return nil, errors.New("asset list exceeds Scan pagination limit")
		}
		var response accountTokensResponse
		query := url.Values{
			"account": {account},
			"skip":    {strconv.Itoa(skip)},
			"limit":   {strconv.Itoa(pageSize)},
		}
		if err := c.getJSON(ctx, base+"/account/tokens", query, &response); err != nil {
			return nil, err
		}
		if response.Status != "1" {
			return nil, errors.New("Scan account tokens request failed")
		}
		if response.Result == nil {
			return nil, errors.New("Scan account tokens response is invalid")
		}
		if response.Result.Total == nil || response.Result.List == nil {
			return nil, errors.New("Scan account tokens response is invalid")
		}
		total := *response.Result.Total
		list := *response.Result.List
		all = append(all, list...)
		if total < 0 || skip+len(list) > total {
			return nil, errors.New("Scan account tokens response has invalid total")
		}
		if skip+len(list) == total {
			return all, nil
		}
		if len(list) != pageSize {
			return nil, errors.New("Scan account tokens response is truncated")
		}
	}
}

func (c *Client) GetTokenInfos(ctx context.Context, chainID int, contracts []string) ([]TokenInfo, error) {
	base, err := c.baseURL(chainID)
	if err != nil {
		return nil, err
	}
	var all []TokenInfo
	for start := 0; start < len(contracts); start += infoBatchSize {
		end := start + infoBatchSize
		if end > len(contracts) {
			end = len(contracts)
		}
		var response tokenInfosResponse
		query := url.Values{"contracts": {strings.Join(contracts[start:end], ",")}}
		if err := c.getJSON(ctx, base+"/token/tokeninfos", query, &response); err != nil {
			return nil, err
		}
		if response.Status != "1" {
			return nil, errors.New("Scan token infos request failed")
		}
		if response.Result == nil {
			return nil, errors.New("Scan token infos response is invalid")
		}
		all = append(all, (*response.Result)...)
	}
	return all, nil
}

func (c *Client) baseURL(chainID int) (string, error) {
	switch chainID {
	case mainnetChainID:
		if c.mainnetURL == "" {
			return "", errors.New("Scan mainnet URL is empty")
		}
		return c.mainnetURL, nil
	case testnetChainID:
		if c.testnetURL == "" {
			return "", errors.New("Scan testnet URL is empty")
		}
		return c.testnetURL, nil
	default:
		return "", errors.New("unsupported chainId")
	}
}

func (c *Client) getJSON(ctx context.Context, endpoint string, query url.Values, target any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+query.Encode(), nil)
	if err != nil {
		return errors.New("cannot create Scan request")
	}
	request.Header.Set("Accept", "application/json")
	response, err := c.httpClient.Do(request)
	if err != nil {
		return errors.New("Scan request failed")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("Scan request returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponse+1))
	if err != nil {
		return errors.New("Scan response cannot be read")
	}
	if len(body) > maxResponse {
		return errors.New("Scan response is too large")
	}
	if err := json.Unmarshal(body, target); err != nil {
		return errors.New("Scan response is invalid JSON")
	}
	return nil
}

type accountTokensResponse struct {
	Status  string               `json:"status"`
	Message string               `json:"message"`
	Result  *accountTokensResult `json:"result"`
}

type accountTokensResult struct {
	Total *int            `json:"total"`
	List  *[]AccountToken `json:"list"`
}

type tokenInfosResponse struct {
	Status  string       `json:"status"`
	Message string       `json:"message"`
	Result  *[]TokenInfo `json:"result"`
}
