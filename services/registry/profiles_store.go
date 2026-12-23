package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// profileView is the FR8 contractor profile + the partner's identity.
type profileView struct {
	PartnerID         string   `json:"partner_id"`
	Username          string   `json:"username"`
	DisplayName       string   `json:"display_name"`
	Availability      string   `json:"availability"`
	Skills            []string `json:"skills"`
	Contact           string   `json:"contact"`
	Bio               string   `json:"bio"`
	UpdatedAt         string   `json:"updated_at,omitempty"`
	ProfileVisibility string   `json:"profile_visibility"` // FR69
}

type profileStore interface {
	GetProfile(ctx context.Context, collectiveID, partnerID string) (profileView, error)
	UpsertProfile(ctx context.Context, collectiveID, partnerID, availability string, skills []string, contact, bio string) error
}

type pgxProfileStore struct {
	pool *pgxpool.Pool
}

// GetProfile returns the partner's identity always, and the profile fields if a
// row exists (defaulting to an empty/unavailable profile if not — a partner who
// has never edited theirs still resolves).
func (s pgxProfileStore) GetProfile(ctx context.Context, collectiveID, partnerID string) (profileView, error) {
	var v profileView
	var updated *time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT p.id::text, p.username, p.display_name,
		       COALESCE(cp.availability, 'unavailable'),
		       COALESCE(cp.skills, '{}'),
		       COALESCE(cp.contact, ''),
		       COALESCE(cp.bio, ''),
		       cp.updated_at,
		       COALESCE(p.profile_visibility, 'collective')
		FROM partners p
		LEFT JOIN contractor_profiles cp ON cp.partner_id = p.id
		WHERE p.collective_id = $1 AND p.id = $2
	`, collectiveID, partnerID).Scan(&v.PartnerID, &v.Username, &v.DisplayName,
		&v.Availability, &v.Skills, &v.Contact, &v.Bio, &updated, &v.ProfileVisibility)
	if err != nil {
		return profileView{}, err
	}
	if updated != nil {
		v.UpdatedAt = updated.UTC().Format(time.RFC3339)
	}
	return v, nil
}

func (s pgxProfileStore) UpsertProfile(ctx context.Context, collectiveID, partnerID, availability string, skills []string, contact, bio string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO contractor_profiles (partner_id, collective_id, availability, skills, contact, bio, updated_at)
		VALUES ($1, $2, $3, $4, NULLIF($5,''), NULLIF($6,''), now())
		ON CONFLICT (partner_id) DO UPDATE SET
		  availability = EXCLUDED.availability,
		  skills       = EXCLUDED.skills,
		  contact      = EXCLUDED.contact,
		  bio          = EXCLUDED.bio,
		  updated_at   = now()
	`, partnerID, collectiveID, availability, skills, contact, bio)
	return err
}
