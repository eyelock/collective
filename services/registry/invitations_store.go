package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// invitationView is the inviter's list shape (the raw token is never returned
// after creation — only its existence + status). Workspace-scoped invites carry
// the card they were struck from (tier='associate', ADR-0077); collective-scoped
// invites carry no card (tier='partner', ADR-0120).
type invitationView struct {
	ID           string `json:"invitation_id"`
	Tier         string `json:"tier"`
	InviteeName  string `json:"invitee_username"`
	InviteeEmail string `json:"invitee_email"` // who the invite was sent to (durable; username is NULL until accept)
	CardID       string `json:"card_id,omitempty"`
	Status       string `json:"status"`
	ExpiresAt    string `json:"expires_at"`
	CreatedAt    string `json:"created_at"`
}

// acceptResult is the identity a freshly-accepted invitation yields — enough
// for the gateway to mint the member session token (ADR-0045).
type acceptResult struct {
	PartnerID      string `json:"partner_id"`
	Username       string `json:"username"`
	CollectiveID   string `json:"collective_id"`
	CollectiveSlug string `json:"collective_slug"`
	Tier           string `json:"tier"`
}

// errInviteUsernameTaken is returned when an invitation's username already
// belongs to a partner in the collective (accept can't mint a duplicate).
var errInviteUsernameTaken = errors.New("username already taken in this collective")

type invitationStore interface {
	CreateInvitation(ctx context.Context, collectiveID, workspaceID, inviterID, cardID, email, onboardingJSON, tokenHash string, expiresAt time.Time) (string, error)
	// ListInvitations returns a workspace's Partner invites, newest first,
	// bounded by limit/offset (ADR-0139).
	ListInvitations(ctx context.Context, collectiveID, workspaceID string, limit, offset int) ([]invitationView, error)
	RevokeInvitation(ctx context.Context, collectiveID, invitationID string) (int64, error)

	// CreateCollectiveInvitation mints a collective-direct Partner invite
	// (ADR-0120): card-less, workspace-less, tier='partner', anchored to the
	// collective rather than any workspace. The admin supplies the invitee's email
	// (a real Keycloak login is created at activation, which requires one).
	CreateCollectiveInvitation(ctx context.Context, collectiveID, inviterID, email, tokenHash string, expiresAt time.Time) (string, error)
	// ListCollectiveInvitations lists this collective's Partner invites (any
	// status) for the admin console — the collective-scoped peer of
	// ListInvitations, newest first, bounded by limit/offset (ADR-0139).
	ListCollectiveInvitations(ctx context.Context, collectiveID string, limit, offset int) ([]invitationView, error)

	// DescribeInvitation peeks a pending invitation by token hash WITHOUT
	// consuming it (ADR-0120). The gateway needs the invitee email + tier +
	// collective slug to create the Keycloak user BEFORE the consuming accept.
	// Returns errInviteNotAcceptable for an expired/used/unknown token.
	DescribeInvitation(ctx context.Context, tokenHash string, now time.Time) (inviteDescriptor, error)

	// AcceptInvitation validates+consumes the token and provisions the partner
	// with the SUPPLIED partner id (the Keycloak user's sub, ADR-0120 — no more
	// member tokens) plus the invitee-supplied username + display name (ADR-0069).
	// Branches on the invitation's tier (one transaction):
	//   - 'associate' (ADR-0077 bring-on-board): create the durable
	//     network_membership edge with the card's owner as introducer and mark
	//     the card converted.
	//   - 'partner' (ADR-0120 collective-direct): provision the new Partner's own
	//     workspace + workspace.owner + the current template set — NO introducer
	//     edge, no card. Mirrors nomination-approve so the end-state is identical
	//     to invite→associate→nominate→partner minus the intermediate edge.
	AcceptInvitation(ctx context.Context, tokenHash, partnerID, username, displayName string, now time.Time) (acceptResult, error)
}

// inviteDescriptor is the read-only peek the gateway uses to create the Keycloak
// user before the consuming accept (ADR-0120).
type inviteDescriptor struct {
	Tier           string
	Email          string
	CollectiveSlug string
}

type pgxInvitationStore struct {
	pool *pgxpool.Pool
}

func (s pgxInvitationStore) CreateInvitation(ctx context.Context, collectiveID, workspaceID, inviterID, cardID, email, onboardingJSON, tokenHash string, expiresAt time.Time) (string, error) {
	if onboardingJSON == "" {
		onboardingJSON = "{}"
	}
	// The workspace-scoped invite is always 'associate' — it brings a Partner's
	// card on board (ADR-0077). (The 'partner' tier is the collective-scoped lane,
	// CreateCollectiveInvitation, ADR-0120.) invitee_email is the card's contact —
	// the Associate's login is created from it at activation. invitee_username /
	// invitee_display_name are left NULL — the invitee supplies them at activation.
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO invitations
		  (collective_id, token_hash, inviter_partner_id, workspace_id, tier,
		   card_id, invitee_email, onboarding_context, expires_at)
		VALUES ($1,$2,$3,$4,'associate',$5,$6,$7::jsonb,$8)
		RETURNING id::text
	`, collectiveID, tokenHash, inviterID, workspaceID,
		cardID, email, onboardingJSON, expiresAt).Scan(&id)
	return id, err
}

func (s pgxInvitationStore) ListInvitations(ctx context.Context, collectiveID, workspaceID string, limit, offset int) ([]invitationView, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, tier, COALESCE(invitee_username,''), COALESCE(invitee_email,''),
		       COALESCE(card_id::text,''), status, expires_at, created_at
		FROM invitations
		WHERE collective_id = $1 AND workspace_id = $2
		ORDER BY created_at DESC
		LIMIT $3 OFFSET $4
	`, collectiveID, workspaceID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []invitationView{}
	for rows.Next() {
		var v invitationView
		var expires, created time.Time
		if err := rows.Scan(&v.ID, &v.Tier, &v.InviteeName, &v.InviteeEmail, &v.CardID, &v.Status, &expires, &created); err != nil {
			return nil, err
		}
		v.ExpiresAt = expires.UTC().Format(time.RFC3339)
		v.CreatedAt = created.UTC().Format(time.RFC3339)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s pgxInvitationStore) CreateCollectiveInvitation(ctx context.Context, collectiveID, inviterID, email, tokenHash string, expiresAt time.Time) (string, error) {
	// A collective-direct Partner invite (ADR-0120): tier='partner', no workspace,
	// no card. The admin-supplied email rides the row → used to create the Keycloak
	// login at activation. onboarding_context keeps its column default ('{}').
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO invitations
		  (collective_id, token_hash, inviter_partner_id, workspace_id, tier, card_id, invitee_email, expires_at)
		VALUES ($1,$2,$3,NULL,'partner',NULL,$4,$5)
		RETURNING id::text
	`, collectiveID, tokenHash, inviterID, email, expiresAt).Scan(&id)
	return id, err
}

// DescribeInvitation peeks a pending invitation by token hash without consuming
// it (ADR-0120): the gateway reads email+tier+slug to create the Keycloak user
// before the consuming accept. A non-pending/expired/unknown token is reported
// as errInviteNotAcceptable (pgx.ErrNoRows for genuinely unknown).
func (s pgxInvitationStore) DescribeInvitation(ctx context.Context, tokenHash string, now time.Time) (inviteDescriptor, error) {
	var (
		d         inviteDescriptor
		status    string
		expiresAt time.Time
		email     *string
	)
	err := s.pool.QueryRow(ctx, `
		SELECT i.tier, i.invitee_email, i.status, i.expires_at, c.slug
		FROM invitations i JOIN collectives c ON c.id = i.collective_id
		WHERE i.token_hash = $1
	`, tokenHash).Scan(&d.Tier, &email, &status, &expiresAt, &d.CollectiveSlug)
	if errors.Is(err, pgx.ErrNoRows) {
		return inviteDescriptor{}, pgx.ErrNoRows
	}
	if err != nil {
		return inviteDescriptor{}, err
	}
	if ok, _, _ := canAcceptInvite(status, expiresAt, now); !ok {
		return inviteDescriptor{}, errInviteNotAcceptable
	}
	if email != nil {
		d.Email = *email
	}
	return d, nil
}

func (s pgxInvitationStore) ListCollectiveInvitations(ctx context.Context, collectiveID string, limit, offset int) ([]invitationView, error) {
	// Lazily transition any pending invite whose TTL has passed. Expiry is
	// otherwise only ever applied on an accept attempt (AcceptInvitation) or a
	// token peek (DescribeInvitation) — without this, a dead invite nobody
	// tries to use sits at status='pending' forever instead of surfacing under
	// the Expired tab.
	if _, err := s.pool.Exec(ctx, `
		UPDATE invitations SET status='expired'
		WHERE collective_id = $1 AND tier = 'partner' AND status = 'pending' AND expires_at < now()
	`, collectiveID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, tier, COALESCE(invitee_username,''), COALESCE(invitee_email,''),
		       COALESCE(card_id::text,''), status, expires_at, created_at
		FROM invitations
		WHERE collective_id = $1 AND tier = 'partner'
		ORDER BY created_at DESC
		LIMIT $2 OFFSET $3
	`, collectiveID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []invitationView{}
	for rows.Next() {
		var v invitationView
		var expires, created time.Time
		if err := rows.Scan(&v.ID, &v.Tier, &v.InviteeName, &v.InviteeEmail, &v.CardID, &v.Status, &expires, &created); err != nil {
			return nil, err
		}
		v.ExpiresAt = expires.UTC().Format(time.RFC3339)
		v.CreatedAt = created.UTC().Format(time.RFC3339)
		out = append(out, v)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("invitation list truncated at LIMIT cap",
			"collective_id", collectiveID, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s pgxInvitationStore) RevokeInvitation(ctx context.Context, collectiveID, invitationID string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE invitations SET status='revoked'
		WHERE collective_id=$1 AND id=$2 AND status='pending'
	`, collectiveID, invitationID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s pgxInvitationStore) AcceptInvitation(ctx context.Context, tokenHash, partnerID, username, displayName string, now time.Time) (acceptResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return acceptResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// username + displayName are supplied by the invitee at activation (ADR-0069);
	// the invitation row no longer carries them. workspace_id + card_id are NULL
	// for a collective-direct Partner invite (ADR-0120), so both scan into pointers.
	var (
		invID, collectiveID, tier, status, inviterID string
		workspaceID, cardID                          *string
		expiresAt                                    time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT id::text, collective_id::text, workspace_id::text, tier,
		       status, expires_at, card_id::text, inviter_partner_id::text
		FROM invitations WHERE token_hash = $1 FOR UPDATE
	`, tokenHash).Scan(&invID, &collectiveID, &workspaceID, &tier, &status, &expiresAt, &cardID, &inviterID)
	if errors.Is(err, pgx.ErrNoRows) {
		return acceptResult{}, pgx.ErrNoRows
	}
	if err != nil {
		return acceptResult{}, err
	}

	ok, expired, _ := canAcceptInvite(status, expiresAt, now)
	if !ok {
		if expired {
			_, _ = tx.Exec(ctx, `UPDATE invitations SET status='expired' WHERE id=$1`, invID)
			_ = tx.Commit(ctx)
		}
		return acceptResult{}, errInviteNotAcceptable
	}

	// Username must be free in this collective.
	var taken bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM partners WHERE collective_id=$1 AND username=$2)`,
		collectiveID, username).Scan(&taken); err != nil {
		return acceptResult{}, err
	}
	if taken {
		return acceptResult{}, errInviteUsernameTaken
	}

	// Mint the partner row with the SUPPLIED id (the Keycloak user's sub, ADR-0120),
	// so the token's sub claim resolves to this partner with no partner_id attribute.
	if _, err := tx.Exec(ctx, `
		INSERT INTO partners (id, collective_id, username, display_name)
		VALUES ($1, $2, $3, $4)
	`, partnerID, collectiveID, username, displayName); err != nil {
		return acceptResult{}, err
	}

	// Baseline collective.member role — every Partner holds it at collective
	// scope (channel:create and future member-level grants hang here).
	if _, err := tx.Exec(ctx, `
		INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
		SELECT $1, r.id, 'collective', $2, $2
		FROM roles r WHERE r.slug = 'collective.member' AND r.collective_id IS NULL
		ON CONFLICT DO NOTHING
	`, partnerID, collectiveID); err != nil {
		return acceptResult{}, err
	}

	// The two lanes diverge here (ADR-0120). A collective-direct Partner invite
	// (tier='partner') has no originating workspace and no card: provision the new
	// Partner's own workspace + workspace.owner + the current template set, and
	// create NO introducer edge (a Partner is unattached, not personally
	// vouched-for). An Associate invite (tier='associate', ADR-0077) creates the
	// durable introducer edge off the inviting Partner's workspace and converts
	// the card it was struck from.
	var edgeID string
	if tier == tierPartner {
		// Mirror nomination-approve (nominations_store.go) so a directly-invited
		// Partner is indistinguishable from a graduated one.
		var newWsID string
		if err := tx.QueryRow(ctx, `
			INSERT INTO workspaces (collective_id, slug, display_name)
			VALUES ($1, $2, $3) RETURNING id::text
		`, collectiveID, username, displayName+"'s workspace").Scan(&newWsID); err != nil {
			return acceptResult{}, err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id, granted_by)
			VALUES ($1, (SELECT id FROM roles WHERE slug='workspace.owner' AND collective_id IS NULL),
			        'workspace', $2, $3, $4)
		`, partnerID, newWsID, collectiveID, inviterID); err != nil {
			return acceptResult{}, err
		}
		// Copy-on-create (ADR-0095) — every partner-birth path seeds templates;
		// omitting it here would birth a Partner with no agents.
		if _, _, err := copyTemplatesInto(ctx, tx, collectiveID, partnerID, newWsID); err != nil {
			return acceptResult{}, err
		}
	} else {
		// Introducer = the inviting workspace's owner (attribution lands on the Partner).
		wsID := ""
		if workspaceID != nil {
			wsID = *workspaceID
		}
		var introducer string
		if err := tx.QueryRow(ctx, `
			SELECT partner_id::text FROM role_assignments
			WHERE scope_type='workspace' AND scope_id=$1
			  AND role_id=(SELECT id FROM roles WHERE slug='workspace.owner' AND collective_id IS NULL)
			LIMIT 1
		`, wsID).Scan(&introducer); err != nil {
			return acceptResult{}, err
		}
		// Create the durable Associate edge (ADR-0077 — finishing work never demotes;
		// removal is a separate explicit act).
		if err := tx.QueryRow(ctx, `
			INSERT INTO network_membership (collective_id, workspace_id, introducer_partner_id, member_partner_id, tier)
			VALUES ($1, $2, $3, $4, 'associate') RETURNING id::text
		`, collectiveID, wsID, introducer, partnerID).Scan(&edgeID); err != nil {
			return acceptResult{}, err
		}
		// Mark the card converted + link the minted member for history (ADR-0077).
		if cardID != nil && *cardID != "" {
			if _, err := tx.Exec(ctx, `
				UPDATE contractor_cards SET status='converted', member_partner_id=$2, updated_at=now()
				WHERE collective_id=$3 AND id=$1
			`, *cardID, partnerID, collectiveID); err != nil {
				return acceptResult{}, err
			}
		}
	}

	// Mark accepted + emit.
	if _, err := tx.Exec(ctx, `
		UPDATE invitations SET status='accepted', accepted_partner_id=$2, accepted_at=now() WHERE id=$1
	`, invID, partnerID); err != nil {
		return acceptResult{}, err
	}
	if err := emitOutbox(ctx, tx, collectiveID, "membership.invite_accepted", map[string]any{
		"invitation_id": invID, "partner_id": partnerID, "tier": tier, "edge_id": edgeID,
	}); err != nil {
		return acceptResult{}, err
	}

	var slug string
	if err := tx.QueryRow(ctx, `SELECT slug FROM collectives WHERE id=$1`, collectiveID).Scan(&slug); err != nil {
		return acceptResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return acceptResult{}, err
	}
	return acceptResult{PartnerID: partnerID, Username: username, CollectiveID: collectiveID, CollectiveSlug: slug, Tier: tier}, nil
}

// errInviteNotAcceptable is returned when an invitation is not pending / has
// expired (a 409 to the caller).
var errInviteNotAcceptable = errors.New("invitation is not acceptable")
