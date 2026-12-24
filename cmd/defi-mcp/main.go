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

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/scan"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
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
	rpcClient, err := infrarpc.NewClient(config.RPCMainnetURL, config.RPCTestnetURL, nil)
	if err != nil {
		log.Fatal(err)
	}
	defer rpcClient.Close()
	core, err := pospool.NewCoreClient(config.CoreRPCMainnetURL)
	if err != nil {
		log.Fatal("invalid DEFI_MCP_CORE_RPC_MAINNET_URL")
	}
	defer core.Close()
	pools := service.NewPoSService(rpcClient, core)
	assetService := service.NewAssetService(scan.NewClient(config.ScanMainnetURL, config.ScanTestnetURL, nil), pools)
	c := swappi.NewClient(rpcClient)
	wall := wallfreex.NewClient(rpcClient, nil, config.WallFreeXQuoteURL)
	// Each network warms independently and retries failed verification within
	// a minute. Quotes still read fresh reserves and discover missing pairs.
	const refreshInterval = time.Minute
	for _, id := range []int{service.MainnetChainID, service.TestnetChainID} {
		go c.RunRefresh(ctx, id, refreshInterval)
		go func() {
			for ctx.Err() == nil {
				if err := wall.Verify(ctx, id); err == nil {
					return
				}
				log.Printf("WallFreeX deployment check failed for chain %d, will retry", id)
				select {
				case <-ctx.Done():
					return
				case <-time.After(refreshInterval):
				}
			}
		}()
	}
	handler := newHandlerWithPoS(assetService, service.NewTransferService(rpcClient), service.NewApprovalService(rpcClient),
		service.NewSwapService(c, wall, rpcClient), service.NewTransactionService(rpcClient), pools)
	// scripts/start.sh waits for this message after initialization and a successful bind.
	log.Printf("listening on %s", listener.Addr())
	if err := serve(ctx, listener, handler); err != nil {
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
	return newHandlerWithServices(assetService, transferService, approvalService, nil, nil)
}

func newHandlerWithServices(assets *service.AssetService, transfers *service.TransferService, approvals *service.ApprovalService, swaps *service.SwapService, transactions *service.TransactionService) http.Handler {
	return newHandlerWithPoS(assets, transfers, approvals, swaps, transactions, nil)
}

func newHandlerWithPoS(assets *service.AssetService, transfers *service.TransferService, approvals *service.ApprovalService, swaps *service.SwapService, transactions *service.TransactionService, pools *service.PoSService) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/mcp", http.MaxBytesHandler(mcp.NewHandlerWithPoS(assets, transfers, approvals, swaps, transactions, pools), 1<<20))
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
