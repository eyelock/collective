// Package collective resolves a collective slug (the value JWT validation
// gives us) to its UUID (the value SQL needs). Cache the lookup at startup;
// refresh on cache miss (extracted ADR-0176 — foundational package ahead of
// the Tier 1 handler-bearing domain sweep, since callerCollectiveUUID's
// resolve-and-deny-401 shape is needed by nearly every domain's handlers).
package collective

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/httpx"
)

// Resolver maps a collective slug to its UUID. The production implementation
// is *Cache; CallerUUID depends on this interface (ADR-0030) so every
// handler's collective-resolution branch can be unit-tested with a fake.
type Resolver interface {
	Resolve(ctx context.Context, slug string) (string, error)
}

type Cache struct {
	db     *pgxpool.Pool
	mu     sync.RWMutex
	bySlug map[string]string // slug → UUID
}

func NewCache(ctx context.Context, db *pgxpool.Pool) (*Cache, error) {
	c := &Cache{db: db, bySlug: map[string]string{}}
	if err := c.refresh(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Cache) refresh(ctx context.Context) error {
	rows, err := c.db.Query(ctx, `SELECT slug, id::text FROM collectives`)
	if err != nil {
		return err
	}
	defer rows.Close()
	fresh := map[string]string{}
	for rows.Next() {
		var slug, id string
		if err := rows.Scan(&slug, &id); err != nil {
			return err
		}
		fresh[slug] = id
	}
	c.mu.Lock()
	c.bySlug = fresh
	c.mu.Unlock()
	return nil
}

func (c *Cache) Resolve(ctx context.Context, slug string) (string, error) {
	if slug == "" {
		return "", errors.New("missing collective_id")
	}
	c.mu.RLock()
	if id, ok := c.bySlug[slug]; ok {
		c.mu.RUnlock()
		return id, nil
	}
	c.mu.RUnlock()
	if err := c.refresh(ctx); err != nil {
		return "", err
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if id, ok := c.bySlug[slug]; ok {
		return id, nil
	}
	return "", errors.New("unknown collective")
}

// CallerUUID resolves slug (the caller's collective, already verified by the
// auth middleware) to its UUID via r, writing a 401 denial and returning ""
// on any resolution failure — the shape every domain's handlers use to turn
// an authenticated request's collective slug into the UUID SQL needs.
func CallerUUID(ctx context.Context, w http.ResponseWriter, r Resolver, slug string) string {
	id, err := r.Resolve(ctx, slug)
	if err != nil {
		httpx.RespondJSON(w, http.StatusUnauthorized, map[string]string{
			"status": "denied",
			"reason": "collective_id: " + err.Error(),
		})
		return ""
	}
	return id
}
