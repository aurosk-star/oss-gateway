package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"oneimg/internal/app"
	"oneimg/internal/platform/config"
	"oneimg/internal/platform/postgres"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if len(os.Args) == 2 && os.Args[1] == "--migrate-only" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		database, err := postgres.Open(ctx, cfg)
		if err != nil {
			return err
		}
		defer database.Close()
		return postgres.Migrate(ctx, database)
	}
	application, err := app.New(context.Background(), cfg)
	if err != nil {
		return err
	}
	defer application.Close()
	server := &http.Server{
		Addr:              cfg.HTTPAddress(),
		Handler:           application.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	servers := []*http.Server{server}
	if handler := application.S3Handler(); handler != nil {
		servers = append(servers, &http.Server{
			Addr: cfg.S3ListenAddr, Handler: handler,
			ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 3 * time.Minute,
			WriteTimeout: 5 * time.Minute, IdleTimeout: 60 * time.Second,
			MaxHeaderBytes: 32 << 10,
		})
	}
	var listeners []net.Listener
	for _, srv := range servers {
		listener, err := net.Listen("tcp", srv.Addr)
		if err != nil {
			for _, opened := range listeners {
				_ = opened.Close()
			}
			return fmt.Errorf("listen on %s: %w", srv.Addr, err)
		}
		listeners = append(listeners, listener)
	}
	serverErrors := make(chan error, len(servers))
	for i, srv := range servers {
		log.Printf("HTTP listening on %s", srv.Addr)
		go func() { serverErrors <- srv.Serve(listeners[i]) }()
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(signals)
	var serveErr error
	select {
	case err := <-serverErrors:
		if !errors.Is(err, http.ErrServerClosed) {
			serveErr = err
		}
	case <-signals:
	}
	shutdownContext, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, srv := range servers {
		if err := srv.Shutdown(shutdownContext); err != nil {
			log.Printf("graceful shutdown failed: %v", err)
			_ = srv.Close()
		}
	}
	return serveErr
}
