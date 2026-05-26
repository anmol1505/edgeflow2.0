#!/bin/bash
# run-origin.sh — Starts a simple HTTP origin server for testing EdgeFlow.
#
# Usage:
#   ./scripts/run-origin.sh [port]
#
# Default port: 3000

set -euo pipefail

PORT="${1:-3000}"

echo "Starting mock origin server on :${PORT} ..."

exec go run -v /dev/stdin <<'GOEOF'
package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "3000"
	}
	if len(os.Args) > 1 {
		port = os.Args[1]
	}

	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"message":    "Hello from mock origin",
			"path":       r.URL.Path,
			"method":     r.Method,
			"timestamp":  time.Now().Format(time.RFC3339),
			"headers":    r.Header,
		})
	})

	http.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		json.NewEncoder(w).Encode(map[string]string{"status": "healthy"})
	})

	http.HandleFunc("/slow", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(2 * time.Second)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{
			"message": "slow response completed",
		})
	})

	addr := fmt.Sprintf(":%s", port)
	log.Printf("Mock origin listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, nil))
}
GOEOF
