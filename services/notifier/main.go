// Notifier — projects per-Partner notifications from the interactions log.
//
// Reads from interactions (like the meter) rather than the outbox, so it can
// be re-derived from scratch by resetting its checkpoint. Idempotent via the
// uniq_notifications index — re-running cannot double-insert.
//
// File layout:
//
//	main.go        startup, poll loop, HTTP health
//	projection.go  deriveNotifications (pure), projectOnce (DB loop)
//	expiry.go      expireStaleThreads, expireStaleProposals, detectSLABreaches
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	emailadapter "github.com/eyelock/collective/adapters/email"
	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/env"
	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/libs/outbound"
)

const consumerName = "notifier"

// discussionConsumerName is the separate checkpoint for the discussion-forum
// fan-out feed (Phase 3 #4 / ADR-0051 §4).
const discussionConsumerName = "notifier-discussion"

// listTruncationLimit mirrors the LIMIT 500 defensive cap on the projection
// batch queries in this package (ADR-0139 S5). #394 interim mitigation: log a
// warning when a batch hits the cap, so silent truncation is observable.
const listTruncationLimit = 500

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	port := getenv("NOTIFIER_PORT", "7400")
	dbURL := getenv("DATABASE_URL", "postgres://collective:dev@localhost:5432/collective?sslmode=disable")
	// Projection cadence. The notifier reads the interactions / discussion feed
	// (themselves projected from the outbox by the logger) and fans them out to
	// notification rows. The end-to-end inbox latency is two polling hops
	// (logger drain + this projection). Tightening this interval shrinks the
	// second hop so the E2E poll windows clear it with margin even under CI
	// load. Overridable via NOTIFIER_POLL_INTERVAL (a Go duration); CI sets it
	// low. Floored so a typo can't turn the loop into a busy-spin.
	pollInterval := parsePollInterval(os.Getenv("NOTIFIER_POLL_INTERVAL"), 500*time.Millisecond)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		logger.Error("postgres connect failed", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		logger.Error("postgres ping failed", "err", err)
		os.Exit(1)
	}
	if err := ensureCheckpoint(ctx, pool); err != nil {
		logger.Error("checkpoint init failed", "err", err)
		os.Exit(1)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			respondJSON(w, http.StatusServiceUnavailable, map[string]string{"service": "notifier", "status": "db_unreachable"})
			return
		}
		respondJSON(w, http.StatusOK, map[string]string{"service": "notifier", "status": "ok"})
	})

	httpSrv := &http.Server{
		Addr:         ":" + port,
		Handler:      withRequestLogging(logger, mux),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}
	go func() {
		logger.Info("notifier listening", "port", port)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("notifier http failed", "err", err)
			os.Exit(1)
		}
	}()

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	expiryInterval := 30 * 24 * time.Hour
	if v := os.Getenv("REVIEW_EXPIRY"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			expiryInterval = d
		}
	}
	proposalExpiry := 14 * 24 * time.Hour
	if v := os.Getenv("CONSULTANCY_PROPOSAL_EXPIRY"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			proposalExpiry = d
		}
	}
	tickInterval := 60 * time.Second
	if v := os.Getenv("EXPIRY_TICK_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			tickInterval = d
		}
	}
	expiryTicker := time.NewTicker(tickInterval)
	defer expiryTicker.Stop()

	deliveryTicker := time.NewTicker(1 * time.Second)
	defer deliveryTicker.Stop()

	gatewayURL := inboundEnv()

	// Fetch notification sender creds from gateway (ADR-0102 §6).
	// Requires COLLECTIVE_SIGNING_KEY_PEM (shared with gateway) and
	// COLLECTIVE_ID for the collective this notifier serves.
	collectiveID := getenv("COLLECTIVE_ID", "0c000000-0000-0000-0000-000000000000")
	signerIssuer := getenv("GATEWAY_PUBLIC_URL", "http://localhost:7100")
	pem := getenv("COLLECTIVE_SIGNING_KEY_PEM", "")
	if pem == "" {
		logger.Error("COLLECTIVE_SIGNING_KEY_PEM is required — run 'make dev-keys' to generate a dev key (ADR-0071)")
		os.Exit(1)
	}
	inboundSigner, err := auth.NewSignerFromPEM(signerIssuer, []byte(pem))
	if err != nil {
		logger.Error("inbound signer init failed", "err", err)
		os.Exit(1)
	}
	logger.Info("inbound call-token signer ready", "issuer", signerIssuer)

	// Outbound delivery has moved behind the gateway (ADR-0122): the notifier
	// orchestrates the queue but holds no credentials and constructs no delivery
	// adapters. The designated-sender creds are still fetched here for the one
	// remaining notifier-side use — polling the sender mailbox for inbound IMAP.
	var imapCfg emailadapter.Config
	if emailCreds, found, ferr := fetchNotificationSenderCreds(ctx, gatewayURL, collectiveID, inboundSigner); ferr != nil {
		logger.Warn("could not fetch email notification sender creds — inbound IMAP disabled", "err", ferr)
	} else if !found {
		logger.Info("no email notification sender configured — inbound IMAP disabled")
	} else {
		imapCfg = senderConfig(emailCreds)
		logger.Info("email notification sender configured", "imap_poll", imapCfg.InboundMode == emailadapter.InboundModeIMAPPoll)
	}

	// Periodically re-fetch notification sender creds so a newly designated
	// sender is picked up without a restart (NOTIFIER_CREDS_REFRESH_INTERVAL,
	// default 60s). Useful in E2E where the integration is created after startup.
	credsRefreshInterval := 60 * time.Second
	if v := os.Getenv("NOTIFIER_CREDS_REFRESH_INTERVAL"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d >= time.Second {
			credsRefreshInterval = d
		}
	}
	credsRefreshTicker := time.NewTicker(credsRefreshInterval)
	defer credsRefreshTicker.Stop()

	mailbox := inboundMailbox{CollectiveID: collectiveID, LookupTXT: txtLookup(os.Getenv("INBOUND_DKIM_RECORDS_FILE"))}
	if os.Getenv("INBOUND_DKIM_RECORDS_FILE") != "" {
		logger.Warn("INBOUND_DKIM_RECORDS_FILE is set — DKIM keys are read from it; for development stacks only")
	}

	inboundTicker := time.NewTicker(2 * time.Second)
	defer inboundTicker.Stop()

	logger.Info("notifier projection loop starting", "poll_interval", pollInterval, "review_expiry", expiryInterval)
	for {
		select {
		case <-stop:
			logger.Info("notifier shutting down")
			shutdownCtx, c := context.WithTimeout(context.Background(), 5*time.Second)
			defer c()
			_ = httpSrv.Shutdown(shutdownCtx)
			return
		case <-expiryTicker.C:
			if n, err := expireStaleThreads(ctx, pool, expiryInterval); err != nil {
				logger.Error("expiry tick failed", "err", err)
			} else if n > 0 {
				logger.Info("expired review threads", "count", n)
			}
			if n, err := expireStaleProposals(ctx, pool, proposalExpiry); err != nil {
				logger.Error("consultancy proposal expiry tick failed", "err", err)
			} else if n > 0 {
				logger.Info("expired consultancy proposals", "count", n)
			}
			if n, err := detectSLABreaches(ctx, pool); err != nil {
				logger.Error("consultancy SLA breach sweep failed", "err", err)
			} else if n > 0 {
				logger.Info("recorded consultancy SLA breaches", "count", n)
			}
		case <-ticker.C:
			n, err := projectOnce(ctx, logger, pool)
			if err != nil {
				logger.Error("projection failed", "err", err)
			} else if n > 0 {
				logger.Info("emitted batch", "notifications", n)
			}
			dn, err := projectDiscussionsOnce(ctx, logger, pool)
			if err != nil {
				logger.Error("discussion projection failed", "err", err)
				continue
			}
			if dn > 0 {
				logger.Info("emitted discussion batch", "notifications", dn)
			}
			sn, err := projectScheduleOnce(ctx, logger, pool)
			if err != nil {
				logger.Error("schedule projection failed", "err", err)
				continue
			}
			if sn > 0 {
				logger.Info("emitted schedule batch", "notifications", sn)
			}
		case <-deliveryTicker.C:
			if n, err := drainDeliveries(ctx, logger, pool, gatewayURL, inboundSigner); err != nil {
				logger.Error("delivery drain failed", "err", err)
			} else if n > 0 {
				logger.Info("processed deliveries", "count", n)
			}
		case <-credsRefreshTicker.C:
			if emailCreds, found, ferr := fetchNotificationSenderCreds(ctx, gatewayURL, collectiveID, inboundSigner); ferr != nil {
				logger.Warn("creds refresh failed", "err", ferr)
			} else if found {
				imapCfg = senderConfig(emailCreds)
				logger.Info("email notification sender refreshed", "imap_poll", imapCfg.InboundMode == emailadapter.InboundModeIMAPPoll)
			} else {
				imapCfg = emailadapter.Config{}
				logger.Info("email notification sender cleared (no sender designated)")
			}
		case <-inboundTicker.C:
			if n, err := drainIMAPInbound(ctx, logger, pool, imapCfg, gatewayURL, inboundSigner, mailbox); err != nil {
				logger.Error("inbound drain failed", "err", err)
			} else if n > 0 {
				logger.Info("processed inbound messages", "count", n)
			}
		}
	}
}

func ensureCheckpoint(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := pool.Exec(ctx, `
		INSERT INTO notifier_checkpoint (consumer) VALUES ($1)
		ON CONFLICT (consumer) DO NOTHING
	`, consumerName); err != nil {
		return err
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO notifier_checkpoint (consumer) VALUES ($1)
		ON CONFLICT (consumer) DO NOTHING
	`, discussionConsumerName); err != nil {
		return err
	}
	_, err := pool.Exec(ctx, `
		INSERT INTO notifier_checkpoint (consumer) VALUES ($1)
		ON CONFLICT (consumer) DO NOTHING
	`, scheduleConsumerName)
	return err
}

func respondJSON(w http.ResponseWriter, status int, body any) {
	httpx.RespondJSON(w, status, body)
}

func withRequestLogging(logger *slog.Logger, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: 200}
		h.ServeHTTP(sw, r)
		logger.Info("request", "method", r.Method, "path", r.URL.Path, "status", sw.status, "dur_ms", time.Since(start).Milliseconds())
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// senderConfig builds the mailbox configuration from the designated sender's
// credentials. The mailbox host is supplied by a member, so it is dialled
// through the outbound guard.
func senderConfig(creds map[string]string) emailadapter.Config {
	cfg := emailadapter.ConfigFromCreds(creds)
	cfg.Dial = outbound.DialContext
	return cfg
}

// fetchNotificationSenderCreds retrieves the decrypted credential map for the
// collective's designated notification sender email instance (ADR-0102 §6).
// Mints a call-token with audience collective:internal/email-config — the
// same key-pair pattern as the inbound-dispatch hop (ADR-0071).
func fetchNotificationSenderCreds(ctx context.Context, gatewayURL, collectiveID string, signer *auth.Signer) (map[string]string, bool, error) {
	if _, err := uuid.Parse(collectiveID); err != nil {
		return nil, false, fmt.Errorf("invalid collective_id: %w", err)
	}
	tok, err := signer.Mint(auth.CallTokenClaims{
		CollectiveID: collectiveID,
	}, "collective:internal/email-config", 0)
	if err != nil {
		return nil, false, fmt.Errorf("mint call-token: %w", err)
	}
	url := strings.TrimRight(gatewayURL, "/") + "/v1/internal/email-notification-sender"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("gateway request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return nil, false, nil
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, false, fmt.Errorf("gateway %d: %s", resp.StatusCode, body)
	}
	var payload struct {
		Credentials map[string]string `json:"credentials"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, false, fmt.Errorf("decode response: %w", err)
	}
	return payload.Credentials, true, nil
}

func getenv(k, def string) string {
	return env.Get(k, def)
}

// minPollInterval floors the projection cadence so a misconfigured
// NOTIFIER_POLL_INTERVAL (e.g. "1ms" or "0s") can't turn the loop into a
// busy-spin that hammers Postgres.
const minPollInterval = 50 * time.Millisecond

// parsePollInterval resolves the projection ticker interval from the raw
// NOTIFIER_POLL_INTERVAL value. Empty or unparseable falls back to def; a
// parsed value below the floor is clamped up to minPollInterval. Pure so the
// clamp + fallback rules are unit-testable without spinning the loop.
func parsePollInterval(raw string, def time.Duration) time.Duration {
	if raw == "" {
		return def
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return def
	}
	if d < minPollInterval {
		return minPollInterval
	}
	return d
}
