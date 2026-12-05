// reference-validator runs the existing reference parsers near object storage.
// It deliberately initializes no database, COS SDK, provider or API router.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
)

var buildCommit = "development"

const validatorDrainTimeout = 60 * time.Second

func wrapValidatorHandler(handler http.Handler, commit string, startedAt int64) http.Handler {
	healthBody, _ := json.Marshal(struct {
		OK        bool   `json:"ok"`
		Commit    string `json:"commit"`
		StartTime int64  `json:"start_time"`
	}{
		OK:        true,
		Commit:    commit,
		StartTime: startedAt,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Reference-Validator-Commit", commit)
		if r.URL.Path == "/healthz" {
			w.Header().Set("Cache-Control", "no-store")
			if r.Method != http.MethodGet {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(healthBody)
			return
		}
		handler.ServeHTTP(w, r)
	})
}

func main() {
	listen := flag.String("listen", "127.0.0.1:9000", "HTTP listen address behind a trusted TLS ingress")
	flag.Parse()
	keys, err := common.ReadRestrictedSecretFile("REFERENCE_VALIDATOR_KEYS", "REFERENCE_VALIDATOR_KEYS_FILE")
	if err != nil {
		fail("validator key configuration is invalid")
	}
	handler, err := service.NewReferenceValidatorHandler(keys, os.Getenv("REFERENCE_VALIDATOR_COS_HOST"))
	if err != nil {
		fail("validator configuration is invalid")
	}
	identified := wrapValidatorHandler(handler, buildCommit, time.Now().Unix())
	server := &http.Server{Addr: *listen, Handler: identified, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 0, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	if err := runValidatorServer(server); err != nil {
		fail("validator HTTP server stopped: " + err.Error())
	}
}

func runValidatorServer(server *http.Server) error {
	serveErrs := make(chan error, 1)
	go func() {
		serveErrs <- server.ListenAndServe()
	}()
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	select {
	case err := <-serveErrs:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-sigCh:
		drainCtx, cancel := context.WithTimeout(context.Background(), validatorDrainTimeout)
		defer cancel()
		if err := server.Shutdown(drainCtx); err != nil {
			fmt.Fprintln(os.Stderr, "validator graceful shutdown incomplete:", err)
		}
		return nil
	}
}

func fail(message string) { fmt.Fprintln(os.Stderr, message); os.Exit(1) }
