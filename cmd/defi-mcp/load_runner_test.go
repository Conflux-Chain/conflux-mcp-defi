package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/scan"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

const (
	loadTokens = "list_whitelisted_tokens"
	loadPools  = "list_pos_pools"
	loadAssets = "get_asset_overview"
)

type loadKey struct {
	id   int
	tool string
}

type fault struct {
	id           int
	source, mode string
}

type loadFixture struct {
	session *mcp.ClientSession
	sources map[loadKey]map[string]*loadSource
}

func newLoadFixture(t *testing.T) *loadFixture {
	t.Helper()
	t.Logf("%s %s/%s GOMAXPROCS=%d, loopback, 2ms per upstream HTTP request, 429 quota=0, DEX refresh disabled",
		runtime.Version(), runtime.GOOS, runtime.GOARCH, runtime.GOMAXPROCS(0))
	if *fullLoad {
		// These tests run serially. Keep loopback connections open to avoid
		// exhausting ephemeral ports when client, service and RPC share a host.
		original, ok := http.DefaultTransport.(*http.Transport)
		if !ok {
			t.Fatal("load test requires the standard HTTP transport")
		}
		transport := original.Clone()
		transport.MaxIdleConnsPerHost = 256
		transport.MaxIdleConns = 512
		http.DefaultTransport = transport
		t.Cleanup(func() {
			transport.CloseIdleConnections()
			http.DefaultTransport = original
		})
		t.Log("test HTTP transport: max idle connections 512, per host 256")
	}
	f := &loadFixture{sources: make(map[loadKey]map[string]*loadSource)}
	coreCalls := loadCoreSamples()
	// Separate eSpace endpoints attribute overlapping calls without instrumenting the service.
	endpoint := func(id int, tool, kind string) string {
		key := loadKey{id, tool}
		if f.sources[key] == nil {
			f.sources[key] = make(map[string]*loadSource)
		}
		src := newLoadSource(t, id, kind, coreCalls[id])
		f.sources[key][kind] = src
		server := httptest.NewServer(src)
		t.Cleanup(server.Close)
		return server.URL
	}
	espace := func(tool string) *rpc.Client {
		c, err := rpc.NewClient(endpoint(1030, tool, "espace"), endpoint(71, tool, "espace"), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		return c
	}
	core, err := pospool.NewCoreClient(endpoint(1030, loadPools, "core"), endpoint(71, loadPools, "core"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(core.Close)
	index := scan.NewClient(endpoint(1030, loadAssets, "scan"), endpoint(71, loadAssets, "scan"), nil)
	assets := service.NewAssetService(index, service.NewPoSService(espace(loadAssets), nil))
	pools := service.NewPoSService(espace(loadPools), core)
	session, ctx, closeSession := servicesMCPClient(t, newHandlerWithPoS(assets, nil, nil, nil, nil, pools))
	t.Cleanup(closeSession)
	f.session = session
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{loadTokens, loadPools, loadAssets} {
		if !slices.ContainsFunc(tools.Tools, func(tool *mcp.Tool) bool { return tool.Name == name && tool.OutputSchema != nil }) {
			t.Fatal("missing tool or schema", name)
		}
	}
	return f
}

func (f *loadFixture) inject(fail fault) {
	for key, byKind := range f.sources {
		for kind, s := range byKind {
			s.quota.Store(math.MaxInt64)
			s.mode.Store("")
			if key.id == fail.id && kind == fail.source {
				s.mode.Store(fail.mode)
				if fail.mode == "429" {
					s.quota.Store(0)
				}
			}
		}
	}
}

type loadResult struct {
	elapsed time.Duration
	result  *mcp.CallToolResult
	err     error
}

// Fixed mix, closed loop. Each worker issues the next call after receiving its response.
// Discovery, scenario setup and the business assertions are outside the timed interval.
func (f *loadFixture) phase(t *testing.T, label string, workers, n int, ids []int, fail fault) time.Duration {
	t.Helper()
	var keys []loadKey
	var params []*mcp.CallToolParams
	for _, id := range ids {
		for _, name := range []string{loadTokens, loadPools, loadAssets} {
			args := map[string]any{"chainId": id}
			if name == loadAssets {
				args["address"] = swapOwner
			}
			keys = append(keys, loadKey{id, name})
			params = append(params, &mcp.CallToolParams{Name: name, Arguments: args})
		}
	}
	samples := make([]loadResult, len(keys)*n)
	var next atomic.Int64
	var wg sync.WaitGroup
	f.inject(fail)
	start := time.Now()
	for range workers {
		wg.Go(func() {
			for {
				i := int(next.Add(1) - 1)
				if i >= len(samples) {
					return
				}
				ctx, cancel := context.WithTimeout(t.Context(), 32*time.Second)
				began := time.Now()
				result, err := f.session.CallTool(ctx, params[i%len(keys)])
				samples[i] = loadResult{time.Since(began), result, err}
				cancel()
			}
		})
	}
	wg.Wait()
	duration := time.Since(start)
	for k, key := range keys {
		outage := ""
		if key.id == fail.id {
			outage = fail.source
		}
		times := make([]time.Duration, 0, n)
		counts := map[string]int{}
		want, missing := key.expected(outage)
		reported := false
		var note string
		for i := k; i < len(samples); i += len(keys) {
			sample := samples[i]
			times = append(times, sample.elapsed)
			status, detail := key.classify(sample)
			counts[status]++
			if status != "ok" && note == "" {
				note = " detail=" + detail
			}
			if !reported && (status != want || status == "degraded" && detail != missing) {
				t.Errorf("%s %v: got %s (%s), want %s (%s)", label, key, status, detail, want, missing)
				reported = true
			}
		}
		slices.Sort(times)
		percentile := func(p int) time.Duration { return times[(p*n+99)/100-1].Round(time.Microsecond) }
		usage := f.usage(t, key, outage, n)
		pct := func(count int) float64 { return 100 * float64(count) / float64(n) }
		t.Logf("%s %d %s n=%d rps=%.1f p50=%s p95=%s p99=%s ok=%d degraded=%d(%.2f%%) toolErr=%d transportErr=%d invalid=%d errors=%.2f%% %s%s",
			label, key.id, key.tool, n, float64(n)/duration.Seconds(), percentile(50), percentile(95), percentile(99),
			counts["ok"], counts["degraded"], pct(counts["degraded"]), counts["tool"], counts["transport"], counts["invalid"],
			pct(n-counts["ok"]-counts["degraded"]), usage, note)
	}
	return duration
}

// Compare observed HTTP traffic with the expected cost of this fixed fixture.
func (f *loadFixture) usage(t *testing.T, k loadKey, outage string, n int) string {
	t.Helper()
	want := map[string]loadCount{}
	switch k.tool {
	case loadPools:
		want["espace"], want["core"] = loadCount{3, 7}, loadCount{3, 19}
		if k.id == 71 {
			want["espace"], want["core"] = loadCount{3, 4}, loadCount{3, 6}
		}
		if outage == "core" || outage == "espace" {
			want[outage] = loadCount{1, 0}
		}
	case loadAssets:
		want["scan"], want["espace"] = loadCount{1, 0}, loadCount{8, 9}
		if outage == "scan" {
			want["espace"] = loadCount{}
		}
		if outage == "espace" {
			want["espace"] = loadCount{1, 0}
		}
	}
	var usage strings.Builder
	var rpcTotal, subcalls int64
	for _, kind := range []string{"espace", "core", "scan"} {
		source := f.sources[k][kind]
		var c loadCount
		if source != nil {
			c = source.take()
		}
		per := want[kind]
		if c.requests != int64(n)*per.requests || c.subcalls != int64(n)*per.subcalls {
			t.Errorf("%v %s usage %+v, expected %d x %+v", k, kind, c, n, per)
		}
		fmt.Fprintf(&usage, "%s=%d ", kind, c.requests)
		if kind != "scan" {
			rpcTotal += c.requests
		}
		subcalls += c.subcalls
	}
	return fmt.Sprintf("%srpc/call=%.2f subcalls=%d", usage.String(), float64(rpcTotal)/float64(n), subcalls)
}

func (k loadKey) expected(outage string) (status, missing string) {
	if k.tool == loadAssets && (outage == "scan" || outage == "espace") {
		return "tool", ""
	}
	if k.tool == loadPools {
		switch outage {
		case "espace":
			if k.id == 71 {
				return "degraded", "missing e-test5.annual,e-test5.fee,e-test6.annual,e-test6.fee"
			}
			return "degraded", "missing PHX V1.annual,ABC.annual,ABC.fee,Nucleon.fee,SHUI.fee"
		case "core":
			if k.id == 71 {
				return "degraded", "missing e-test5.fee,e-test6.fee"
			}
			return "degraded", "missing ABC.fee,PHX V2.annual,PHX V2.fee,Nucleon.fee,SHUI.fee"
		}
	}
	return "ok", ""
}

func (k loadKey) classify(sample loadResult) (string, string) {
	if sample.err != nil {
		return "transport", sample.err.Error()
	}
	res := sample.result
	if res == nil || len(res.Content) != 1 {
		return "invalid", "missing result"
	}
	block, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		return "invalid", "missing text"
	}
	if res.IsError {
		if res.StructuredContent != nil || !strings.Contains(block.Text, "cannot be verified") {
			return "invalid", block.Text
		}
		return "tool", block.Text
	}
	data, ok := res.StructuredContent.(map[string]any)
	if !ok || data["chainId"] != json.Number(fmt.Sprint(k.id)) {
		return "invalid", "wrong network"
	}
	var decoded map[string]any
	decoder := json.NewDecoder(strings.NewReader(block.Text))
	decoder.UseNumber()
	if !json.Valid([]byte(block.Text)) || decoder.Decode(&decoded) != nil || !reflect.DeepEqual(decoded, data) {
		return "invalid", "text differs from structured content"
	}
	switch k.tool {
	case loadTokens:
		tokens, _ := data["tokens"].([]any)
		if (k.id == 1030 && len(tokens) != 17) || (k.id == 71 && len(tokens) != 12) {
			return "invalid", "unexpected whitelist"
		}
	case loadAssets:
		if data["walletTotalQuote"] != "500" || data["totalQuote"] != "18501" || data["valuationStatus"] != "complete" {
			return "invalid", "incorrect wallet or PoS balances"
		}
	case loadPools:
		var list service.PoolList
		if json.Unmarshal([]byte(block.Text), &list) != nil {
			return "invalid", "invalid pool list"
		}
		return classifyPools(k.id, list.Pools)
	}
	return "ok", ""
}

// Compare with the healthy fixture, including the three expected nulls from #22.
func classifyPools(id int, pools []service.PoolInfo) (string, string) {
	type rates struct{ name, annual, fee string }
	sample := []rates{
		{"PHX V1", "7.34", ""}, {"ABC", "7.34", "8"}, {"PHX V2", "10.49", "10"},
		{"Nucleon", "", "10"}, {"SHUI", "", "19"},
	}
	if id == 71 {
		sample = []rates{{"e-test5", "7.34", "10"}, {"e-test6", "7.34", "10"}}
	}
	if len(pools) != len(sample) {
		return "invalid", "incomplete pool list"
	}
	var lost []string
	check := func(field string, got *string, want string) bool {
		if got != nil {
			return want != "" && *got == want
		}
		if want != "" {
			lost = append(lost, field)
		}
		return true
	}
	for i, p := range pools {
		want := sample[i]
		if p.Name != want.name || !check(p.Name+".annual", p.AnnualizedRate.Percent, want.annual) ||
			!check(p.Name+".fee", p.ServiceFeePercent, want.fee) {
			return "invalid", "unexpected rates for " + p.Name
		}
	}
	if len(lost) > 0 {
		return "degraded", "missing " + strings.Join(lost, ",")
	}
	return "ok", ""
}
