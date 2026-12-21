package scan

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestClientListAccountTokensFetchesAllPages(t *testing.T) {
	const account = "0x672158893ce87d812befd2209bc1b7818fe48b2a"
	total := 101
	var requests []string
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/account/tokens" {
			t.Fatalf("path = %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("account"); got != account {
			t.Errorf("account = %q, want %q", got, account)
		}
		if got := r.URL.Query().Get("tokenType"); got != "" {
			t.Errorf("tokenType = %q, want omitted", got)
		}
		requests = append(requests, r.URL.Query().Get("skip"))
		skip, _ := strconv.Atoi(r.URL.Query().Get("skip"))
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit != 100 {
			t.Errorf("limit = %d, want 100", limit)
		}
		items := make([]AccountToken, 0)
		start, end := skip, skip+limit
		if end > 101 {
			end = 101
		}
		for i := start; i < end; i++ {
			items = append(items, AccountToken{Type: "ERC20", Contract: "0x" + strconv.FormatInt(int64(i+1), 16), Amount: "1", Decimals: 18})
		}
		_ = json.NewEncoder(w).Encode(accountTokensResponse{Status: "1", Message: "OK", Result: &accountTokensResult{Total: &total, List: &items}})
	}))
	defer httpServer.Close()

	client := NewClient(httpServer.URL, httpServer.URL, httpServer.Client())
	assets, err := client.ListAccountTokens(context.Background(), 1030, account)
	if err != nil {
		t.Fatal(err)
	}
	if len(assets) != 101 || requests[0] != "0" || requests[1] != "100" {
		t.Fatalf("got %d assets with skips %v", len(assets), requests)
	}
}

func TestClientListAccountTokensRejectsBusinessError(t *testing.T) {
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(accountTokensResponse{Status: "0", Message: "temporarily unavailable"})
	}))
	defer httpServer.Close()

	client := NewClient(httpServer.URL, httpServer.URL, httpServer.Client())
	if _, err := client.ListAccountTokens(context.Background(), 71, "0x672158893ce87d812befd2209bc1b7818fe48b2a"); err == nil {
		t.Fatal("business error must fail")
	}
}

func TestClientGetTokenInfosBatchesThirtyContracts(t *testing.T) {
	var batchSizes []int
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contracts := splitComma(r.URL.Query().Get("contracts"))
		batchSizes = append(batchSizes, len(contracts))
		result := make([]TokenInfo, 0, len(contracts))
		for _, contract := range contracts {
			result = append(result, TokenInfo{Contract: contract, Name: "Token", Symbol: "T", Decimals: 18})
		}
		_ = json.NewEncoder(w).Encode(tokenInfosResponse{Status: "1", Message: "OK", Result: &result})
	}))
	defer httpServer.Close()

	contracts := make([]string, 31)
	for i := range contracts {
		contracts[i] = "0x" + strconv.FormatInt(int64(i+1), 16)
	}
	client := NewClient(httpServer.URL, httpServer.URL, httpServer.Client())
	infos, err := client.GetTokenInfos(context.Background(), 1030, contracts)
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 31 || len(batchSizes) != 2 || batchSizes[0] != 30 || batchSizes[1] != 1 {
		t.Fatalf("got %d infos in batches %v", len(infos), batchSizes)
	}
}

func TestClientRejectsTruncatedAccountTokensPage(t *testing.T) {
	total := 101
	items := []AccountToken{{Type: "ERC20", Amount: "1"}}
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(accountTokensResponse{
			Status:  "1",
			Message: "OK",
			Result:  &accountTokensResult{Total: &total, List: &items},
		})
	}))
	defer httpServer.Close()

	client := NewClient(httpServer.URL, httpServer.URL, httpServer.Client())
	if _, err := client.ListAccountTokens(context.Background(), 1030, "0x672158893ce87d812befd2209bc1b7818fe48b2a"); err == nil {
		t.Fatal("truncated page must fail")
	}
}

func TestClientRejectsMissingAccountTokensResult(t *testing.T) {
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"1","message":"OK"}`))
	}))
	defer httpServer.Close()

	client := NewClient(httpServer.URL, httpServer.URL, httpServer.Client())
	if _, err := client.ListAccountTokens(context.Background(), 1030, "0x672158893ce87d812befd2209bc1b7818fe48b2a"); err == nil {
		t.Fatal("missing result must fail")
	}
}

func TestClientRejectsIncompleteAccountTokensResult(t *testing.T) {
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"1","message":"OK","result":{}}`))
	}))
	defer httpServer.Close()

	client := NewClient(httpServer.URL, httpServer.URL, httpServer.Client())
	if _, err := client.ListAccountTokens(context.Background(), 1030, "0x672158893ce87d812befd2209bc1b7818fe48b2a"); err == nil {
		t.Fatal("incomplete result must fail")
	}
}

func TestClientRejectsOversizedResponse(t *testing.T) {
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"1","message":"` + strings.Repeat("x", maxResponse) + `"}`))
	}))
	defer httpServer.Close()

	client := NewClient(httpServer.URL, httpServer.URL, httpServer.Client())
	if _, err := client.ListAccountTokens(context.Background(), 1030, "0x672158893ce87d812befd2209bc1b7818fe48b2a"); err == nil {
		t.Fatal("oversized response must fail")
	}
}

func TestClientHonorsRequestTimeout(t *testing.T) {
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer httpServer.Close()

	client := NewClient(httpServer.URL, httpServer.URL, &http.Client{Timeout: 10 * time.Millisecond})
	if _, err := client.ListAccountTokens(context.Background(), 1030, "0x672158893ce87d812befd2209bc1b7818fe48b2a"); err == nil {
		t.Fatal("request timeout must fail")
	}
}

func splitComma(value string) []string {
	if value == "" {
		return nil
	}
	return strings.Split(value, ",")
}
