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

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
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
	rpcClient, err := infrarpc.NewClient(config.RPCMainnetURL, config.RPCTestnetURL, nil)
	if err != nil {
		log.Fatal(err)
	}
	defer rpcClient.Close()
	transferService := service.NewTransferService(rpcClient)
	approvalService := service.NewApprovalService(rpcClient)
	if err := serve(ctx, listener, newHandlerWithTransferAndApproval(assetService, transferService, approvalService)); err != nil {
		log.Fatal(err)
	}
}

func newHandler(assetServices ...*service.AssetService) http.Handler {
	var assetService *service.AssetService
	if len(assetServices) > 0 {
		assetService = assetServices[0]
	}
	return handlerForServices(assetService, nil)
}

func newHandlerWithTransfer(assetService *service.AssetService, transferService *service.TransferService) http.Handler {
	return newHandlerWithTransferAndApproval(assetService, transferService, nil)
}

func newHandlerWithTransferAndApproval(assetService *service.AssetService, transferService *service.TransferService, approvalService *service.ApprovalService) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/mcp", http.MaxBytesHandler(mcp.NewHandlerWithTransferAndApproval(assetService, transferService, approvalService), 1<<20))
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "OK")
	})
	return mux
}

func handlerForServices(assetService *service.AssetService, transferService *service.TransferService) http.Handler {
	return newHandlerWithTransfer(assetService, transferService)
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
