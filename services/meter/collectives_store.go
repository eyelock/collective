// Collective slug → UUID resolution for the meter HTTP layer.
package main

import (
	"context"
	"errors"
	"sync"

	"github.com/jackc/pgx/v5/pgxpool"
)

type collectiveCache struct {
	db     *pgxpool.Pool
	mu     sync.RWMutex
	bySlug map[string]string
}

func newCollectiveCache(ctx context.Context, db *pgxpool.Pool) (*collectiveCache, error) {
	c := &collectiveCache{db: db, bySlug: map[string]string{}}
	if err := c.refresh(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *collectiveCache) refresh(ctx context.Context) error {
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

func (c *collectiveCache) resolve(ctx context.Context, slug string) (string, error) {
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
