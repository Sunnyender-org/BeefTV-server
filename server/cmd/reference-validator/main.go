// reference-validator runs the existing reference parsers near object storage.
// It deliberately initializes no database, COS SDK, provider or API router.
package main

import (
	"flag"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
)

var buildCommit = "development"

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
	identified := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Reference-Validator-Commit", buildCommit)
		handler.ServeHTTP(w, r)
	})
	server := &http.Server{Addr: *listen, Handler: identified, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 0, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	if err := server.ListenAndServe(); err != nil {
		fail("validator HTTP server stopped")
	}
}

func fail(message string) { fmt.Fprintln(os.Stderr, message); os.Exit(1) }
