package wallfreex

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testRequest() Request {
	d, _ := DeploymentFor(71)
	return Request{ChainID: 71, In: d.WCFX, Out: d.Candidates[3], ExactIn: true, Fixed: big.NewInt(100)}
}

func candidateJSON(req Request) string {
	row := `[{"type":"v3-pool","address":"0x000000000000000000000000000000000000001%d","tokenIn":{"chainId":71,"address":"%s"},"tokenOut":{"chainId":71,"address":"%s"},"fee":"%d","amountIn":"%d","amountOut":"%d"}]`
	return `{"blockNumber":"1","routeString":"wrong","methodParameters":{"calldata":"0xff"},"route":[` + fmt.Sprintf(row, 1, req.In, req.Out, 500, 35, 65) + "," + fmt.Sprintf(row, 2, req.In, req.Out, 3000, 65, 35) + "]}"
}

func TestWallFreeXCandidates(t *testing.T) {
	for _, exactIn := range []bool{true, false} {
		req := testRequest()
		req.ExactIn = exactIn
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			if len(q) != 6 || q.Get("tokenInChainId") != "71" || q.Get("tokenOutChainId") != "71" || q.Get("tokenInAddress") != req.In.Hex() || q.Get("tokenOutAddress") != req.Out.Hex() || q.Get("amount") != "100" || q.Get("type") != map[bool]string{true: "exactIn", false: "exactOut"}[exactIn] {
				t.Error(q)
			}
			fmt.Fprint(w, candidateJSON(req))
		}))
		c := NewClient(deployRPC{}, srv.Client(), srv.URL)
		if err := c.Verify(t.Context(), 71); err != nil {
			t.Fatal(err)
		}
		got, err := c.Candidates(t.Context(), req)
		srv.Close()
		if err != nil || len(got) != 2 || got[0].Fixed.Int64() != map[bool]int64{true: 35, false: 65}[exactIn] || got[0].Hops[0].Fee != 500 {
			t.Fatal(got, err)
		}
	}
}

func TestWallFreeXRejectCandidate(t *testing.T) {
	req := testRequest()
	for _, tc := range [][2]string{{"71,", "1,"}, {"0012", "0011"}, {"500", "333"}, {"v3-pool", "unknown"}, {req.In.Hex(), req.Out.Hex()}, {`"35"`, `"34"`}, {`"35"`, `"0"`}, {`"35"`, strings.Repeat("9", 80)}} {
		body := strings.Replace(candidateJSON(req), tc[0], tc[1], 1)
		if _, err := decodeRoutes([]byte(body), req); err == nil {
			t.Fatal(tc)
		}
	}
}

func TestWallFreeXRoutingErrors(t *testing.T) {
	for _, tc := range []struct {
		code       int
		body, want string
	}{{429, "secret", "limit"}, {500, "secret", "unavailable"}, {200, "secret", "invalid"}, {200, `{"route":[]}`, "no route"}, {200, strings.Repeat("x", 1<<20+1), "large"}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.code); fmt.Fprint(w, tc.body) }))
		c := NewClient(deployRPC{}, nil, srv.URL)
		if err := c.Verify(t.Context(), 71); err != nil {
			t.Fatal(err)
		}
		_, err := c.Candidates(t.Context(), testRequest())
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "secret") {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err = c.Candidates(ctx, testRequest()); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		srv.Close()
	}
}

func TestWallFreeXRoutingTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer srv.Close()
	hc := srv.Client()
	hc.Timeout = 100 * time.Millisecond
	c := NewClient(deployRPC{}, hc, srv.URL)
	if err := c.Verify(t.Context(), 71); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Candidates(t.Context(), testRequest()); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatal(err)
	}
}
