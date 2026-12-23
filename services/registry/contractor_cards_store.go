package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// cardView is the list/detail shape of a contractor card (ADR-0077). A card is
// a Partner's rolodex entry, not a user — it has no partner identity until it is
// brought on board, at which point MemberUsername resolves the minted Associate.
type cardView struct {
	ID             string   `json:"card_id"`
	Name           string   `json:"name"`
	Skills         []string `json:"skills"`
	Contact        string   `json:"contact"`
	Annotation     string   `json:"annotation"`
	Status         string   `json:"status"`
	MemberUsername string   `json:"member_username,omitempty"` // set once brought on board
	// MemberPartnerID lets the web layer look up the schedule spine's
	// structured availability windows once the card is on board (ADR-0162 §7,
	// the FR8 migration seam) — empty until then.
	MemberPartnerID string `json:"member_partner_id,omitempty"`
	CreatedAt       string `json:"created_at"`
}

// cardStore is the data-access seam (ADR-0030) for contractor cards. Handlers
// depend on this interface, not *pgxpool.Pool, so their branches are
// fake-testable.
type cardStore interface {
	CreateCard(ctx context.Context, collectiveID, ownerID string, in cardInput) (string, error)
	// ListCards pages the owner's rolodex (#600, ADR-0139): callers pass
	// limit+1 rows so the handler can detect a next page the same way
	// admin_http.go does.
	ListCards(ctx context.Context, collectiveID, ownerID string, limit, offset int) ([]cardView, error)
	// CountCards is X-Total-Count for ListCards — a plain owner-scoped
	// COUNT(*), genuinely cheap (unlike #599's relationship-scoped CTE).
	CountCards(ctx context.Context, collectiveID, ownerID string) (int, error)
	CardByID(ctx context.Context, collectiveID, cardID string) (card, error)
	UpdateCard(ctx context.Context, collectiveID, cardID string, in cardInput) error
	DeleteCard(ctx context.Context, collectiveID, cardID string) (int64, error)
}

// card is the internal shape of a contractor_cards row — enough for the
// authority check (owner_partner_id) and the bring-on-board guard (status).
type card struct {
	ID           string
	CollectiveID string
	OwnerID      string
	Name         string
	Status       string
	Contact      string // the FR8 contact (email) — becomes the Associate's login email (ADR-0120)
}

type pgxCardStore struct {
	pool *pgxpool.Pool
}

func (s pgxCardStore) CreateCard(ctx context.Context, collectiveID, ownerID string, in cardInput) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO contractor_cards
		  (collective_id, owner_partner_id, name, skills, contact, annotation)
		VALUES ($1, $2, $3, $4, NULLIF($5,''), NULLIF($6,''))
		RETURNING id::text
	`, collectiveID, ownerID, in.Name, in.Skills, in.Contact, in.Annotation).Scan(&id)
	return id, err
}

func (s pgxCardStore) ListCards(ctx context.Context, collectiveID, ownerID string, limit, offset int) ([]cardView, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT c.id::text, c.name, c.skills,
		       COALESCE(c.contact,''), COALESCE(c.annotation,''), c.status,
		       COALESCE(p.username,''), COALESCE(c.member_partner_id::text,''), c.created_at
		FROM contractor_cards c
		LEFT JOIN partners p ON p.id = c.member_partner_id
		WHERE c.collective_id = $1 AND c.owner_partner_id = $2
		ORDER BY c.status, c.name, c.id
		LIMIT $3 OFFSET $4
	`, collectiveID, ownerID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []cardView{}
	for rows.Next() {
		var v cardView
		var created time.Time
		if err := rows.Scan(&v.ID, &v.Name, &v.Skills, &v.Contact,
			&v.Annotation, &v.Status, &v.MemberUsername, &v.MemberPartnerID, &created); err != nil {
			return nil, err
		}
		v.CreatedAt = created.UTC().Format(time.RFC3339)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s pgxCardStore) CountCards(ctx context.Context, collectiveID, ownerID string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM contractor_cards WHERE collective_id = $1 AND owner_partner_id = $2`,
		collectiveID, ownerID).Scan(&n)
	return n, err
}

func (s pgxCardStore) CardByID(ctx context.Context, collectiveID, cardID string) (card, error) {
	var c card
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, collective_id::text, owner_partner_id::text, name, status, COALESCE(contact,'')
		FROM contractor_cards WHERE collective_id = $1 AND id = $2
	`, collectiveID, cardID).Scan(&c.ID, &c.CollectiveID, &c.OwnerID, &c.Name, &c.Status, &c.Contact)
	return c, err
}

func (s pgxCardStore) UpdateCard(ctx context.Context, collectiveID, cardID string, in cardInput) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE contractor_cards SET
		  name = $3, skills = $4,
		  contact = NULLIF($5,''), annotation = NULLIF($6,''), updated_at = now()
		WHERE collective_id = $1 AND id = $2
	`, collectiveID, cardID, in.Name, in.Skills, in.Contact, in.Annotation)
	return err
}

func (s pgxCardStore) DeleteCard(ctx context.Context, collectiveID, cardID string) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM contractor_cards WHERE collective_id = $1 AND id = $2`, collectiveID, cardID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
