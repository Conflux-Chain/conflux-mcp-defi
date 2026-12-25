package main

import (
	"bytes"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

var fullLoad = flag.Bool("mcp-load", false, "run the full loopback MCP load and fault matrix")

func TestMCPLoadDegradation(t *testing.T) {
	annual, fee := "7.34", "10"
	pools := []service.PoolInfo{
		{Name: "e-test5", AnnualizedRate: service.AnnualizedRate{Percent: &annual}},
		{Name: "e-test6", AnnualizedRate: service.AnnualizedRate{Percent: &annual}, ServiceFeePercent: &fee},
	}
	if status, detail := classifyPools(71, pools); status != "degraded" || detail != "missing e-test5.fee" {
		t.Fatalf("unexpected missing fee classified as %s (%s)", status, detail)
	}
}

func TestMCPLoadRPCAccounting(t *testing.T) {
	// One HTTP request, three RPC units, including one Multicall with two subcalls.
	batch := []byte(fmt.Sprintf(`[
        {"id":1,"method":"eth_chainId"},
        {"id":2,"method":"eth_getBlockByNumber","params":["latest",false]},
        {"id":3,"method":"eth_call","params":[{"to":"0xeff0078910f638cd81996cc117bccd3edf2b072f","data":"0x82ad56cb%064x%064x"}]}
    ]`, 32, 2))
	source := newLoadSource(t, 1030, "espace", nil)
	source.quota.Store(2)
	send := func(body []byte, want int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
		w := httptest.NewRecorder()
		source.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("got %d, want %d", w.Code, want)
		}
	}
	send(batch, http.StatusTooManyRequests)
	source.quota.Store(1)
	single := []byte(`{"id":4,"method":"eth_chainId"}`)
	send(single, 200)
	send(single, 429)
	if got := source.take(); got != (loadCount{requests: 5, subcalls: 2}) {
		t.Fatal(got)
	}
}

func TestMCPLoad(t *testing.T) {
	f := newLoadFixture(t)
	for _, id := range []int{1030, 71} {
		for _, workers := range []int{1, 10, 50} {
			if !*fullLoad && workers != 10 {
				continue
			}
			t.Run(fmt.Sprintf("%d/%d", id, workers), func(t *testing.T) {
				f.phase(t, "warmup", workers, workers, []int{id}, fault{})
				n := 300
				if !*fullLoad {
					n = 5
				}
				f.phase(t, "baseline", workers, n, []int{id}, fault{})
			})
		}
	}
}

func TestMCPLoadFaults(t *testing.T) {
	f := newLoadFixture(t)
	for _, id := range []int{1030, 71} {
		for _, source := range []string{"espace", "core", "scan"} {
			for _, mode := range []string{"429", "503", "timeout"} {
				if !*fullLoad && mode != "429" {
					continue
				}
				t.Run(fmt.Sprintf("%d/%s/%s", id, source, mode), func(t *testing.T) {
					ids := []int{1030, 71}
					f.phase(t, "before", 10, 3, ids, fault{})
					f.phase(t, "during", 10, 3, ids, fault{id, source, mode})
					elapsed := f.phase(t, "after", 10, 3, ids, fault{})
					t.Logf("recovery probe (all 18 responses) %s", elapsed.Round(time.Microsecond))
				})
			}
		}
	}
}
