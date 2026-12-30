package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

const (
	maxAnalyses   = 4
	shutdownGrace = 20 * time.Second
)

// analysisAdmission bounds the admitted request bodies and analyses per process.
// Its state change and reservation occur under one short mutex; after beginDrain
// returns no new request can reserve a slot.
type analysisAdmission struct {
	mu          sync.Mutex
	max, active int
	draining    bool
}

func newAnalysisAdmission(max int) *analysisAdmission {
	return &analysisAdmission{max: max}
}
func (a *analysisAdmission) tryAcquire() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.draining || a.active >= a.max {
		return false
	}
	a.active++
	return true
}
func (a *analysisAdmission) release() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.active--
}
func (a *analysisAdmission) beginDrain() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.draining = true
}
func (a *analysisAdmission) ready() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.draining
}

// serve controls readiness and graceful shutdown. Shutdown stops accepting new
// connections and waits for already admitted requests; timeout forces close and
// reports failure rather than claiming an undrained process exited cleanly.
func serve(ctx context.Context, listener net.Listener, gate *analysisAdmission, grace time.Duration) error {
	server := &http.Server{
		Handler:           routesWithAdmission(gate),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8192,
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		gate.beginDrain()
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		gate.beginDrain()
		shutdown, cancel := context.WithTimeout(context.Background(), grace)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return err
		}
		// Serve always returns when the listener closes.
		err := <-done
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

func run(ctx context.Context) error {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	listener, err := net.Listen("tcp", ":"+port)
	if err != nil {
		return err
	}
	log.Printf("BudgetScope listening on port %s", port)
	return serve(ctx, listener, newAnalysisAdmission(maxAnalyses), shutdownGrace)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}
