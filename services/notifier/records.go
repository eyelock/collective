// records.go — what the projections do with one record at a time.
package main

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// skippedRecords counts, since start, the records the database would not store.
var skippedRecords atomic.Int64

// storeRecord runs one record's writes under a savepoint of the batch
// transaction. A record the database cannot store (a data or integrity error)
// is rolled back, counted and reported as not stored, so the batch carries on.
// Any other error is returned and fails the batch, to be retried.
func storeRecord(ctx context.Context, logger *slog.Logger, tx pgx.Tx, n derivedNotification, write func(pgx.Tx) error) (bool, error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return false, err
	}
	werr := write(sp)
	if werr == nil {
		return true, sp.Commit(ctx)
	}
	if err := sp.Rollback(ctx); err != nil {
		return false, err
	}
	var pgErr *pgconn.PgError
	// SQLSTATE class 22 is a data exception, 23 an integrity constraint.
	if !errors.As(werr, &pgErr) || (!strings.HasPrefix(pgErr.Code, "22") && !strings.HasPrefix(pgErr.Code, "23")) {
		return false, werr
	}
	logger.Warn("notification record skipped",
		"type", n.Type, "recipient", n.RecipientPartner, "subject", n.SubjectID,
		"sqlstate", pgErr.Code, "skipped_total", skippedRecords.Add(1))
	return false, nil
}

// extractID returns the string at key when it is a UUID, else "".
func extractID(raw []byte, key string) string {
	v := extractField(raw, key)
	if uuid.Validate(v) != nil {
		return ""
	}
	return v
}

// previewLimit is the longest preview, in bytes.
const previewLimit = 200

// shorten cuts s to previewLimit without splitting a character.
func shorten(s string) string {
	if len(s) <= previewLimit {
		return s
	}
	return strings.ToValidUTF8(s[:previewLimit], "")
}
