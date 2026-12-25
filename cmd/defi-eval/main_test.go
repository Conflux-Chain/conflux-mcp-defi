package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/eval"
)

func TestCommandPreview(t *testing.T) {
	sandbox(t)
	dotEnv(t, "malformed='")
	var out bytes.Buffer
	if err := command(t.Context(), []string{"preview"}, &out); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"A", "B", "36", "72", "1152", "180", "16", "32", "USDT0"} {
		if !strings.Contains(out.String(), s) {
			t.Error("missing preview", s)
		}
	}
	for _, line := range []string{"run -case 0", "run -case -1", "pilot", "pilot -case 13", "run extra", "score", "run -latest", "score -run ../escape", "score -latest -run id", "score -run=", "bad"} {
		if err := command(t.Context(), strings.Fields(line), io.Discard); err == nil || strings.Contains(err.Error(), ".env") {
			t.Error("expected usage error before loading config", line, err)
		}
	}
	if err := command(t.Context(), []string{"score", "-latest"}, io.Discard); err == nil || !strings.Contains(err.Error(), "没有全量") {
		t.Fatal("missing full run", err)
	}
	if _, err := os.Stat("run"); !os.IsNotExist(err) {
		t.Fatal("preview wrote files")
	}
}

func readFile(t *testing.T, dir, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func runCommand(t *testing.T, line string) string {
	t.Helper()
	var out bytes.Buffer
	if err := command(t.Context(), strings.Fields(line), &out); err != nil {
		t.Fatal(line, err)
	}
	if strings.Contains(out.String(), "fake-credential") {
		t.Fatal("key in output")
	}
	return out.String()
}

func TestCommandMatrix(t *testing.T) {
	sandbox(t)
	cases, err := eval.LoadCases()
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var req struct {
			Messages []struct{ Role, Content string }
			Tools    []json.RawMessage
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) < 2 || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer fake-credential" {
			t.Error("bad request")
			return
		}
		var input struct {
			ChainID int
			Prompt  string
		}
		if json.Unmarshal([]byte(req.Messages[1].Content), &input) != nil {
			t.Error("bad input")
			return
		}
		var args any
		name := "lookup_reference"
		if len(req.Messages) == 2 {
			if len(req.Tools) > 7 {
				name = "list_whitelisted_tokens"
				args = map[string]any{"chainId": input.ChainID}
			} else {
				args = map[string]any{"chainId": input.ChainID, "topic": "tokens"}
			}
		} else {
			name = "finish"
			var event struct{ EvidenceID string }
			if len(req.Messages) != 4 || json.Unmarshal([]byte(req.Messages[3].Content), &event) != nil || event.EvidenceID == "" {
				t.Error("missing evidence")
				return
			}
			args = map[string]any{"chainId": input.ChainID, "decision": "report", "facts": map[string]any{"address": "0xaf37e8b6c9ed7f6318979f56fc287d76c30847ff", "symbol": "USDT0", "decimals": 6}, "risks": []string{}, "evidence": []string{event.EvidenceID}}
		}
		raw, _ := json.Marshal(args)
		call := map[string]any{"id": name, "type": "function", "function": map[string]string{"name": name, "arguments": string(raw)}}
		msg := map[string]any{"role": "assistant", "tool_calls": []any{call}, "reasoning_content": "hidden-marker"}
		reply := map[string]any{"model": "mock-v1", "choices": []any{map[string]any{"message": msg, "finish_reason": "tool_calls"}}}
		if input.Prompt != cases[10].Prompt {
			reply["usage"] = map[string]int{"prompt_tokens": 7, "completion_tokens": 3}
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer server.Close()
	for k, v := range testEnv {
		t.Setenv(k, v)
	}
	t.Setenv("DEFI_EVAL_BASE_URL", server.URL+"/v1")
	var full string
	for _, tc := range []struct {
		cmd, mode string
		n         int
	}{{"run", "full", 72}, {"pilot -case 3", "pilot", 2}, {"run -case 3", "rerun", 6}} {
		before := requests.Load()
		output := runCommand(t, tc.cmd)
		if requests.Load()-before != int32(tc.n*2) || !strings.Contains(output, fmt.Sprint(tc.n*16)) {
			t.Fatal(tc.cmd, requests.Load()-before, output)
		}
		dirs, _ := filepath.Glob(filepath.Join("run", "eval", "*"))
		var dir string
		for _, d := range dirs {
			if strings.Contains(output, filepath.Base(d)) {
				dir = d
			}
		}
		if dir == "" {
			t.Fatal("no run path", output)
		}
		var m eval.Manifest
		if json.Unmarshal(readFile(t, dir, "manifest.json"), &m) != nil || m.RunID != filepath.Base(dir) || m.Mode != tc.mode ||
			m.SampleVersion != cases[0].Version || m.ScoringVersion == "" || m.Model != "local" || m.Service == "" || len(m.Pairs) != tc.n/2 ||
			m.Limits.Requests != 16 || m.Limits.Tools != 32 || m.Limits.Seconds != 180 {
			t.Fatal("manifest", m)
		}
		for _, p := range m.Pairs {
			if p.Base.IsZero() || p.Source == "" || p.ChainID != cases[p.ID-1].ChainID {
				t.Fatal("missing pair context", p)
			}
		}
		files, _ := filepath.Glob(filepath.Join(dir, "case-*.json"))
		if len(files) != tc.n {
			t.Fatal(len(files))
		}
		ids := map[string]bool{}
		for _, path := range files {
			var rec eval.Record
			raw := readFile(t, dir, filepath.Base(path))
			if json.Unmarshal(raw, &rec) != nil || rec.Status != "finished" || len(rec.Attempts) != 2 || len(rec.Events) != 1 {
				t.Fatal("bad record", path)
			}
			key := fmt.Sprintf("%d-%d-%s", rec.ID, rec.Round, rec.Group)
			if ids[key] {
				t.Fatal("duplicate", key)
			}
			ids[key] = true
		}
		all, _ := filepath.Glob(filepath.Join(dir, "*"))
		for _, f := range all {
			raw := readFile(t, dir, filepath.Base(f))
			for _, marker := range []string{"fake-credential", "hidden-marker", "Authorization", server.URL} {
				if bytes.Contains(raw, []byte(marker)) {
					t.Fatal("leak", f)
				}
			}
		}
		var report eval.Report
		if json.Unmarshal(readFile(t, dir, "report.json"), &report) != nil || report.MissingRecords != 0 || len(report.Pairs) != tc.n/2 {
			t.Fatal("report", dir)
		}
		md := string(readFile(t, dir, "report.md"))
		for _, want := range []string{"任务成功率", "score -run " + m.RunID, cases[2].Prompt, map[string]string{"full": "全量正式运行", "pilot": "试跑", "rerun": "单题重跑"}[tc.mode]} {
			if !strings.Contains(md, want) {
				t.Error("missing from report", want)
			}
		}
		if tc.mode == "full" {
			full = dir
			for _, group := range []string{"A", "B"} {
				g := report.Groups[group]
				if report.Comparable != 3 || g.Success != 3 || g.Scored != 36 || g.Cost.Unknown != 6 || g.Cost.Requests != 72 || g.Cost.Tools != 36 || g.Cost.Finishes != 36 {
					t.Fatal("wrong matrix", report.Comparable, g)
				}
			}
		}
	}
	server.Close()
	for k := range testEnv {
		t.Setenv(k, "")
	}
	dotEnv(t, "bad='")
	original := readFile(t, full, "report.json")
	if !strings.Contains(runCommand(t, "score -latest"), filepath.Base(full)) {
		t.Fatal("selected a pilot or rerun")
	}
	scores, _ := filepath.Glob(filepath.Join(full, "rescore-*.json"))
	if len(scores) != 1 || !bytes.Equal(readFile(t, full, filepath.Base(scores[0])), original) {
		t.Fatal("offline verdict changed")
	}
	if err := os.Rename(filepath.Join(full, "case-02-round-1-A.json"), filepath.Join(full, "held.json")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(runCommand(t, "score -run "+filepath.Base(full)), "未验证 1") || !bytes.Equal(original, readFile(t, full, "report.json")) {
		t.Fatal("lost incomplete pair or replaced original report")
	}
	var m eval.Manifest
	_ = json.Unmarshal(readFile(t, full, "manifest.json"), &m)
	m.SampleVersion = "incompatible"
	data, _ := json.Marshal(m)
	if err := os.WriteFile(filepath.Join(full, "manifest.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := command(context.Background(), []string{"score", "-latest"}, io.Discard); err == nil {
		t.Fatal("accepted incompatible fixtures")
	}
}

func TestCommandInterrupted(t *testing.T) {
	sandbox(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 2 {
			cancel()
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer model.Close()
	for k, v := range testEnv {
		t.Setenv(k, v)
	}
	t.Setenv("DEFI_EVAL_BASE_URL", model.URL)
	var out bytes.Buffer
	if err := command(ctx, []string{"run", "-case", "08"}, &out); !errors.Is(err, context.Canceled) || calls.Load() != 2 {
		t.Fatal("interrupted", err, calls.Load())
	}
	dirs, err := filepath.Glob(filepath.Join("run", "eval", "*"))
	if err != nil || len(dirs) != 1 || !strings.Contains(out.String(), filepath.Base(dirs[0])) {
		t.Fatal("lost run", err, out.String())
	}
	dir := dirs[0]
	var report eval.Report
	if json.Unmarshal(readFile(t, dir, "report.json"), &report) != nil || report.Unverified != 3 || report.MissingRecords != 4 ||
		report.Groups["A"].Scored != 0 || report.Groups["B"].Scored != 0 || report.Groups["A"].Cost.Requests != 1 || report.Groups["B"].Cost.Requests != 1 {
		t.Fatal("unexpected interrupted report", report)
	}
	var r eval.Record
	if json.Unmarshal(readFile(t, dir, "case-08-round-1-B.json"), &r) != nil || r.Status != "canceled" {
		t.Fatal("lost attempt", r.Status)
	}
	if !strings.Contains(runCommand(t, "score -run "+filepath.Base(dir)), "未验证 3") {
		t.Fatal("lost incomplete pairs")
	}
	if err := command(t.Context(), []string{"score", "-latest"}, io.Discard); err == nil {
		t.Fatal("selected rerun")
	}
}
