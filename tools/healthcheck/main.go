// Command healthcheck is a zero-dependency liveness probe for distroless images.
//
// Distroless base images carry no shell, curl, or wget, so a compose HEALTHCHECK
// cannot use the usual `curl -f`. This tiny static binary is compiled into each
// Go service image and run as the healthcheck: it does one HTTP GET and exits 0
// on a 2xx response, non-zero otherwise.
//
//	healthcheck                       — GET http://127.0.0.1:8080/health
//	healthcheck http://127.0.0.1:7100/health
//	HEALTHCHECK_URL=… healthcheck
package main

import (
	"context"
	"net/http"
	"os"
	"time"
)

func main() {
	url := "http://127.0.0.1:8080/health"
	if env := os.Getenv("HEALTHCHECK_URL"); env != "" {
		url = env
	}
	if len(os.Args) > 1 {
		url = os.Args[1]
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		os.Exit(1)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		os.Exit(1)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		os.Exit(1)
	}
}
