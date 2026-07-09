package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/drcode-pl/metrics-server-mock/internal/adminapi"
	"github.com/drcode-pl/metrics-server-mock/internal/metricsapi"
	"github.com/drcode-pl/metrics-server-mock/internal/store"
	"github.com/drcode-pl/metrics-server-mock/internal/tlsutil"
)

func main() {
	metricsAddr := flag.String("metrics-addr", ":8443", "HTTPS listen address for the metrics.k8s.io API")
	adminAddr := flag.String("admin-addr", ":8080", "HTTP listen address for the admin API")
	flag.Parse()

	st := store.New()

	cert, err := tlsutil.SelfSignedCert()
	if err != nil {
		log.Fatalf("generate TLS certificate: %v", err)
	}

	metricsSrv := &http.Server{
		Addr:      *metricsAddr,
		Handler:   metricsapi.New(st).Handler(),
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}},
	}
	adminSrv := &http.Server{
		Addr:    *adminAddr,
		Handler: adminapi.New(st).Handler(),
	}

	errCh := make(chan error, 2)
	go func() { errCh <- metricsSrv.ListenAndServeTLS("", "") }()
	go func() { errCh <- adminSrv.ListenAndServe() }()
	log.Printf("metrics API (HTTPS) on %s, admin API (HTTP) on %s", *metricsAddr, *adminAddr)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server error: %v", err)
		}
	case sig := <-stop:
		log.Printf("received %s, shutting down", sig)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = metricsSrv.Shutdown(ctx)
	_ = adminSrv.Shutdown(ctx)
}
