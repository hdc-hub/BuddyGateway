package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"buddy-gateway/internal/auth"
	"buddy-gateway/internal/config"
	"buddy-gateway/internal/router"
	"buddy-gateway/internal/server"
	"buddy-gateway/internal/upstream"
)

func main() {
	dataDir := flag.String("data-dir", "", "Directory for config, accounts, and admin socket")
	sockPath := flag.String("socket", "", "Override Unix domain socket path")
	flag.Parse()

	store, err := config.NewStore(*dataDir)
	if err != nil {
		log.Fatalf("init store: %v", err)
	}

	socket := *sockPath
	if socket == "" {
		socket = store.SocketPath()
	}

	authClient := auth.NewClient(nil)
	upClient := upstream.NewClient()
	rtr := router.New(store, authClient, upClient)
	logs := server.NewLogRing(config.MaxLogEntries)
	if err := logs.OpenUsage(filepath.Join(store.DataDir(), "usage.db")); err != nil {
		log.Printf("usage statistics unavailable: %v", err)
	}
	defer func() {
		if err := logs.CloseUsage(); err != nil {
			log.Printf("usage flush: %v", err)
		}
	}()

	proxySrv := server.NewProxyServer(rtr, logs)
	adminSrv := server.NewAdminServer(proxySrv, socket)

	if err := adminSrv.Start(); err != nil {
		log.Fatalf("start admin socket: %v", err)
	}
	if err := proxySrv.Start(); err != nil {
		// Keep admin server alive so UI can display port conflict error and let user change port.
		log.Printf("warning: proxy server listen failed: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rtr.StartBackgroundLoop(ctx)

	cfg := store.Config()
	fmt.Printf("buddy-core ready | proxy=http://%s:%d | admin=unix://%s\n", cfg.Host, cfg.Port, socket)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	sample := time.NewTicker(time.Minute)
	defer sample.Stop()
loop:
	for {
		select {
		case <-sigCh:
			break loop
		case <-sample.C:
			logs.CaptureBalances(store.Accounts())
		}
	}

	cancel()
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutCancel()
	_ = proxySrv.Stop(shutCtx)
	_ = adminSrv.Stop(shutCtx)
	logs.CaptureBalances(store.Accounts())
}
