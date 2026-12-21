package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/scan"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/mcp"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

func main() {
	config, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp", config.ListenAddress)
	if err != nil {
		log.Fatalf("cannot listen on DEFI_MCP_ADDR: %v", err)
	}
	log.Printf("listening on %s", listener.Addr())
	assetService := service.NewAssetService(scan.NewClient(config.ScanMainnetURL, config.ScanTestnetURL, nil))
	if err := serve(ctx, listener, newHandler(assetService)); err != nil {
		log.Fatal(err)
	}
}

func newHandler(assetServices ...*service.AssetService) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/mcp", http.MaxBytesHandler(mcp.NewHandler(assetServices...), 1<<20))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "OK")
	})
	return mux
}

func serve(ctx context.Context, listener net.Listener, handler http.Handler) error {
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return err
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}
