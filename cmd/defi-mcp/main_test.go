package main

import (
	"bytes"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestBuildVersion(t *testing.T) {
	info := &debug.BuildInfo{
		Main:     debug.Module{Version: "v1.2.3"},
		Settings: []debug.BuildSetting{{Key: "vcs.revision", Value: "abcdef123456"}},
	}
	if got := buildVersion(info); got != "v1.2.3" {
		t.Errorf("version = %q", got)
	}
	info.Main.Version = "(devel)"
	if got := buildVersion(info); got != "abcdef123456" {
		t.Errorf("revision = %q", got)
	}
	for _, empty := range []*debug.BuildInfo{nil, {}, {Main: info.Main}} {
		if got := buildVersion(empty); got != "dev" {
			t.Errorf("fallback = %q", got)
		}
	}
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(old) })
	return &buf
}

func TestHealth(t *testing.T) {
	h := newHandler()
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/health", 200},
		{"POST", "/health", 405},
		{"GET", "/api", 404},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.status || (tc.status == 200 && w.Body.String() != "OK") {
			t.Errorf("%s %s: got %d %q", tc.method, tc.path, w.Code, w.Body)
		}
	}
}

func TestShutdownFinishesActiveRequest(t *testing.T) {
	logs := captureLogs(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	signals := make(chan os.Signal, 1)
	finished := make(chan error, 1)
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signals <- os.Interrupt
		_, _ = io.WriteString(w, "finished")
	})
	go func() { finished <- serve(listener, handler, signals, func() {}) }()
	client := http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get("http://" + listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || string(body) != "finished" {
		t.Fatalf("active request: %q, %v", body, err)
	}
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not shut down")
	}
	for _, want := range []string{"Listening on " + listener.Addr().String(), "version=", "SIGINT", "Server stopped normally"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("missing %q in logs: %s", want, logs)
		}
	}
}

func TestServeFailure(t *testing.T) {
	logs := captureLogs(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener.Close()
	err = serve(listener, newHandler(), nil, func() {})
	if err == nil || !strings.Contains(err.Error(), "HTTP server failed") || strings.Contains(logs.String(), "stopped normally") {
		t.Fatalf("unexpected server failure: %v, logs: %s", err, logs)
	}
}

func TestStopBeforeFirstRequest(t *testing.T) {
	logs := captureLogs(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	signals := make(chan os.Signal, 1)
	signals <- syscall.SIGTERM
	stopped := false
	if err := serve(listener, newHandler(), signals, func() { stopped = true }); err != nil {
		t.Fatal(err)
	}
	if !stopped || !strings.Contains(logs.String(), "SIGTERM") || !strings.Contains(logs.String(), "stopped normally") {
		t.Fatalf("stop before first request: %s", logs)
	}
}
