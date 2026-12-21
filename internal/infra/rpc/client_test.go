package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type testRPCRequest struct {
	Method string `json:"method"`
}

func newTestRPCServer(t *testing.T, result any, rpcError any, started chan<- struct{}) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if started != nil {
			close(started)
		}
		var request testRPCRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		response := map[string]any{"jsonrpc": "2.0", "id": 1}
		if rpcError != nil {
			response["error"] = rpcError
		} else {
			response["result"] = result
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
}

func TestClientRoutesCallsByChainID(t *testing.T) {
	mainnet := newTestRPCServer(t, "0x1030", nil, nil)
	defer mainnet.Close()
	testnet := newTestRPCServer(t, "0x71", nil, nil)
	defer testnet.Close()

	client, err := NewClient(mainnet.URL, testnet.URL, mainnet.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	for _, tc := range []struct {
		chainID int
		want    string
	}{{1030, "0x1030"}, {71, "0x71"}} {
		var got string
		if err := client.Call(context.Background(), tc.chainID, "eth_chainId", &got); err != nil {
			t.Fatalf("chain %d: %v", tc.chainID, err)
		}
		if got != tc.want {
			t.Fatalf("chain %d: got %q, want %q", tc.chainID, got, tc.want)
		}
	}
}

func TestClientRejectsUnsupportedChainID(t *testing.T) {
	server := newTestRPCServer(t, "unexpected", nil, nil)
	defer server.Close()
	client, err := NewClient(server.URL, server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	var result string
	if err := client.Call(context.Background(), 1, "eth_chainId", &result); err == nil || !strings.Contains(err.Error(), "unsupported chainId") {
		t.Fatalf("got %v, want unsupported chainId", err)
	}
}

func TestClientReturnsRPCError(t *testing.T) {
	server := newTestRPCServer(t, nil, map[string]any{"code": -32000, "message": "upstream failure"}, nil)
	defer server.Close()
	client, err := NewClient(server.URL, server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	var result string
	if err := client.Call(context.Background(), 1030, "eth_call", &result); err == nil || !strings.Contains(err.Error(), "RPC call failed") {
		t.Fatalf("got %v, want sanitized RPC error", err)
	}
}

func TestClientHonorsContextCancellation(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
		case <-time.After(250 * time.Millisecond):
		}
	}))
	defer server.Close()
	client, err := NewClient(server.URL, server.URL, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	var result string
	err = client.Call(ctx, 1030, "eth_blockNumber", &result)
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want context deadline exceeded", err)
	}
	<-started
}

func TestNewClientRejectsInvalidEndpoint(t *testing.T) {
	if _, err := NewClient("%", "https://example.com", http.DefaultClient); err == nil {
		t.Fatal("invalid endpoint must fail")
	}
}
