// Command server runs the cold-chain freight forwarding scheduling platform.
package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/coldchain/freight-dispatch/internal/domain"
	"github.com/coldchain/freight-dispatch/internal/service"
	"github.com/coldchain/freight-dispatch/internal/store"
	"github.com/coldchain/freight-dispatch/internal/transport"
	"github.com/coldchain/freight-dispatch/internal/worker"
)

const defaultAddr = ":50405"

func main() {
	addr := getenv("ADDR", defaultAddr)
	snapshotPath := getenv("SNAPSHOT_PATH", "./data/state.json")
	retryInterval := getenvDuration("RETRY_INTERVAL", 3*time.Minute)
	maxAttempts := getenvInt("RETRY_MAX_ATTEMPTS", 3)

	st, err := store.New(domain.RealClock{}, snapshotPath)
	if err != nil {
		log.Fatalf("store init: %v", err)
	}
	retryCfg := domain.RetryConfig{Interval: retryInterval, MaxAttempts: maxAttempts}
	svc := service.NewContainer(st, service.NopGateway{}, retryCfg)
	sched := worker.NewScheduler(
		worker.NewSlotLeaseWorker(st),
		worker.NewAlarmWorker(st),
		worker.NewInsuranceWorker(st),
		worker.NewRetryWorker(st, svc, retryCfg),
	)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	sched.Start(ctx)

	go snapshotLoop(ctx, st, 30*time.Second)

	srv := &http.Server{
		Addr:              addr,
		Handler:           transport.New(svc, sched),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		log.Printf("cold-chain freight dispatch listening on %s", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("listen: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("shutdown signal received")
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutCtx)
	stop()
	sched.Wait()
	if err := st.Snapshot(); err != nil {
		log.Printf("final snapshot: %v", err)
	}
	log.Println("server stopped")
}

func snapshotLoop(ctx context.Context, st *store.Store, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := st.Snapshot(); err != nil {
				log.Printf("snapshot: %v", err)
			}
		}
	}
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func getenvInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return def
}

func getenvDuration(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}
