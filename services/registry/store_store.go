// Store spine data-access seam (ADR-0079, ADR-0030 store pattern).
//
// Handlers depend on storeStore, not *pgxpool.Pool, so their branches are
// fake-testable. Native file content is workspace-encrypted inline here (the
// ADR-0062 substrate); link items and github-repo items carry no bytes.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// storeRow is the list/detail shape of a store.
type storeRow struct {
	ID                   string `json:"store_id"`
	WorkspaceID          string `json:"workspace_id"`
	Backend              string `json:"backend"`
	Name                 string `json:"name"`
	IsDefault            bool   `json:"is_default"`
	Repo                 string `json:"repo,omitempty"`
	PartnerIntegrationID string `json:"partner_integration_id,omitempty"`
	ItemCount            int    `json:"item_count"` // populated by ListStores; 0 elsewhere
	CreatedAt            string `json:"created_at"`
}

// storeItemRow is the list/detail shape of an item. Content bytes are never in
// this view — they stream through the content-fetch path.
type storeItemRow struct {
	ID          string `json:"item_id"`
	StoreID     string `json:"store_id"`
	Kind        string `json:"kind"` // file | link
	Title       string `json:"title"`
	BackendKey  string `json:"backend_key,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	SizeBytes   int64  `json:"size_bytes,omitempty"`
	URL         string `json:"url,omitempty"`
	CreatedAt   string `json:"created_at"`
}

// storeBindingRow is the list shape of a binding (either grain).
type storeBindingRow struct {
	ID          string `json:"binding_id"`
	StoreID     string `json:"store_id"`
	ItemID      string `json:"item_id,omitempty"`
	Grain       string `json:"grain"` // store | item
	ContextKind string `json:"context_kind"`
	ContextID   string `json:"context_id"`
	CreatedAt   string `json:"created_at"`
}

// newStoreInput is the create-store payload (resolved, not raw).
type newStoreInput struct {
	Backend              string
	Name                 string
	IsDefault            bool
	Repo                 string // github-repo
	PartnerIntegrationID string // github-repo
}

// newItemInput is the create-item payload. For a native file, Content holds the
// plaintext bytes (encrypted before persist); for github-repo/link it is nil.
type newItemInput struct {
	Kind        string
	Title       string
	BackendKey  string
	ContentType string
	SizeBytes   int64
	URL         string
	Content     []byte // native file plaintext; nil otherwise
}

type storeStore interface {
	// stores
	CreateStore(ctx context.Context, collectiveID, workspaceID, createdBy string, in newStoreInput) (string, error)
	ListStores(ctx context.Context, collectiveID, workspaceID string) ([]storeRow, error)
	StoreByID(ctx context.Context, collectiveID, storeID string) (storeRow, error)
	// UpdateStoreName renames a store (the library page's edit).
	UpdateStoreName(ctx context.Context, collectiveID, storeID, name string) error
	// GetOrCreateDefaultStore returns the workspace's native "General" store id,
	// creating it on first use (zero-ceremony attach).
	GetOrCreateDefaultStore(ctx context.Context, collectiveID, workspaceID, createdBy string) (string, error)
	DeleteStore(ctx context.Context, collectiveID, storeID string) error

	// items — native file content is encrypted inline (keyStore), so item ops take
	// the workspace id + key store.
	CreateItem(ctx context.Context, collectiveID, storeID, workspaceID, createdBy string, in newItemInput, ks keyEncryptor) (string, error)
	// ListItems returns a native store's items, newest first, bounded by
	// limit/offset (ADR-0139).
	ListItems(ctx context.Context, collectiveID, storeID string, limit, offset int) ([]storeItemRow, error)
	ItemByID(ctx context.Context, collectiveID, itemID string) (storeItemRow, string, error) // returns item + its store id
	// NativeContent decrypts and returns a native file item's bytes.
	NativeContent(ctx context.Context, collectiveID, itemID, workspaceID string, ks keyEncryptor) ([]byte, storeItemRow, error)
	DeleteItem(ctx context.Context, collectiveID, itemID string) error

	// bindings
	CreateBinding(ctx context.Context, collectiveID, storeID, itemID, grain, contextKind, contextID, createdBy string) (string, error)
	ListBindingsForStore(ctx context.Context, collectiveID, storeID string) ([]storeBindingRow, error)
	DeleteBinding(ctx context.Context, collectiveID, bindingID string) error
	// BindingsForContext returns every binding (store + item grain) scoped to a
	// context — the read behind party-guarded visibility.
	BindingsForContext(ctx context.Context, collectiveID, contextKind, contextID string) ([]storeBindingRow, error)
	// SkillPackagingStores returns the store-grain stores bound to a skill
	// (context_kind='skill') — the stores whose items ship in every YNH bundle that
	// carries the skill (ADR-0085). Ordered by binding creation for a stable export
	// tree and deterministic collision reporting.
	SkillPackagingStores(ctx context.Context, collectiveID, skillID string) ([]storeRow, error)
	// ContextsBoundToItem returns the (kind,id) contexts an item is referenced into
	// — used to refuse-or-cascade a delete that would strand a bound context.
	ContextsBoundToStore(ctx context.Context, collectiveID, storeID string) ([]contextRef, error)
	ContextsBoundToItem(ctx context.Context, collectiveID, itemID string) ([]contextRef, error)
	// ContextsForOwner returns the distinct (kind, context_id) contexts touched by
	// any binding of a store the caller OWNS — the single read behind the home
	// stream's "store" medium chip (the owner's stores bound to their asks/
	// projects), so the chip needs no per-row fanout.
	ContextsForOwner(ctx context.Context, collectiveID, ownerPartnerID string) ([]contextRef, error)

	// Party resolution moved to the central party resolver (ADR-0084):
	// IsProjectMemberStore + AskParties were absorbed and deleted (remove-don't-
	// retire). The Store guards now call s.parties (partyResolver), so there is one
	// source of truth for "who are the parties?" per kind.

	// GithubRepoCreds resolves a github-repo store's integration token + repo.
	GithubRepoCreds(ctx context.Context, collectiveID, storeID, workspaceID string, ks keyEncryptor) (token, repo string, err error)
	// S3Creds resolves an s3 store's integration credential map (the gateway stores
	// it as JSON: endpoint_url/access_key/secret_key/bucket/prefix), decrypted.
	S3Creds(ctx context.Context, collectiveID, storeID, workspaceID string, ks keyEncryptor) (s3Creds, error)
}

// keyEncryptor is the encrypt/decrypt seam (libs/skills against the workspace key).
// The pgxKeyStore-backed implementation lives in the server; tests pass a fake.
type keyEncryptor interface {
	Encrypt(ctx context.Context, workspaceID string, plaintext []byte) (ct, iv []byte, err error)
	Decrypt(ctx context.Context, workspaceID string, ct, iv []byte) ([]byte, error)
}

// contextRef is a polymorphic (kind, id) context handle.
type contextRef struct {
	Kind string
	ID   string
}

type pgxStoreStore struct {
	pool *pgxpool.Pool
}

// --- stores -----------------------------------------------------------------

func (s pgxStoreStore) CreateStore(ctx context.Context, collectiveID, workspaceID, createdBy string, in newStoreInput) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO stores (collective_id, workspace_id, backend, name, is_default, repo, partner_integration_id, created_by)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6,''), NULLIF($7,'')::uuid, $8)
		RETURNING id::text
	`, collectiveID, workspaceID, in.Backend, in.Name, in.IsDefault, in.Repo, in.PartnerIntegrationID, createdBy).Scan(&id)
	return id, err
}

func (s pgxStoreStore) ListStores(ctx context.Context, collectiveID, workspaceID string) ([]storeRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT st.id::text, st.workspace_id::text, st.backend, st.name, st.is_default,
		       COALESCE(st.repo,''), COALESCE(st.partner_integration_id::text,''),
		       (SELECT count(*) FROM store_items si WHERE si.store_id = st.id) AS item_count,
		       st.created_at
		FROM stores st
		WHERE st.collective_id = $1 AND st.workspace_id = $2
		ORDER BY st.is_default DESC, st.name
	`, collectiveID, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []storeRow{}
	for rows.Next() {
		var v storeRow
		var created time.Time
		if err := rows.Scan(&v.ID, &v.WorkspaceID, &v.Backend, &v.Name, &v.IsDefault, &v.Repo, &v.PartnerIntegrationID, &v.ItemCount, &created); err != nil {
			return nil, err
		}
		v.CreatedAt = created.UTC().Format(time.RFC3339)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s pgxStoreStore) StoreByID(ctx context.Context, collectiveID, storeID string) (storeRow, error) {
	var v storeRow
	var created time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, workspace_id::text, backend, name, is_default,
		       COALESCE(repo,''), COALESCE(partner_integration_id::text,''), created_at
		FROM stores WHERE collective_id = $1 AND id = $2
	`, collectiveID, storeID).Scan(&v.ID, &v.WorkspaceID, &v.Backend, &v.Name, &v.IsDefault, &v.Repo, &v.PartnerIntegrationID, &created)
	if err != nil {
		return storeRow{}, err
	}
	v.CreatedAt = created.UTC().Format(time.RFC3339)
	return v, nil
}

func (s pgxStoreStore) GetOrCreateDefaultStore(ctx context.Context, collectiveID, workspaceID, createdBy string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx,
		`SELECT id::text FROM stores WHERE collective_id=$1 AND workspace_id=$2 AND is_default`,
		collectiveID, workspaceID).Scan(&id)
	if err == nil {
		return id, nil
	}
	if err != pgx.ErrNoRows {
		return "", err
	}
	// Create the native "General" default. ON CONFLICT guards a concurrent first-use.
	err = s.pool.QueryRow(ctx, `
		INSERT INTO stores (collective_id, workspace_id, backend, name, is_default, created_by)
		VALUES ($1, $2, 'native', 'General', true, $3)
		ON CONFLICT (workspace_id, name) DO NOTHING
		RETURNING id::text
	`, collectiveID, workspaceID, createdBy).Scan(&id)
	if err == pgx.ErrNoRows {
		// A concurrent insert won — re-read.
		return s.GetOrCreateDefaultStore(ctx, collectiveID, workspaceID, createdBy)
	}
	return id, err
}

func (s pgxStoreStore) UpdateStoreName(ctx context.Context, collectiveID, storeID, name string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE stores SET name=$3 WHERE collective_id=$1 AND id=$2`, collectiveID, storeID, name)
	return err
}

func (s pgxStoreStore) DeleteStore(ctx context.Context, collectiveID, storeID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM stores WHERE collective_id=$1 AND id=$2`, collectiveID, storeID)
	return err
}

// --- items ------------------------------------------------------------------

func (s pgxStoreStore) CreateItem(ctx context.Context, collectiveID, storeID, workspaceID, createdBy string, in newItemInput, ks keyEncryptor) (string, error) {
	var ct, iv []byte
	if in.Kind == "file" && in.Content != nil {
		var err error
		ct, iv, err = ks.Encrypt(ctx, workspaceID, in.Content)
		if err != nil {
			return "", err
		}
	}
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO store_items
		  (collective_id, store_id, kind, title, backend_key, content_type, size_bytes, content_encrypted, content_iv, url, created_by)
		VALUES ($1, $2, $3, $4, NULLIF($5,''), NULLIF($6,''), NULLIF($7,0)::bigint, $8, $9, NULLIF($10,''), $11)
		RETURNING id::text
	`, collectiveID, storeID, in.Kind, in.Title, in.BackendKey, in.ContentType, in.SizeBytes, ct, iv, in.URL, createdBy).Scan(&id)
	return id, err
}

func (s pgxStoreStore) ListItems(ctx context.Context, collectiveID, storeID string, limit, offset int) ([]storeItemRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, store_id::text, kind, title, COALESCE(backend_key,''),
		       COALESCE(content_type,''), COALESCE(size_bytes,0), COALESCE(url,''), created_at
		FROM store_items WHERE collective_id=$1 AND store_id=$2
		ORDER BY created_at DESC
		LIMIT $3 OFFSET $4
	`, collectiveID, storeID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanItems(rows)
}

func (s pgxStoreStore) ItemByID(ctx context.Context, collectiveID, itemID string) (storeItemRow, string, error) {
	var v storeItemRow
	var created time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, store_id::text, kind, title, COALESCE(backend_key,''),
		       COALESCE(content_type,''), COALESCE(size_bytes,0), COALESCE(url,''), created_at
		FROM store_items WHERE collective_id=$1 AND id=$2
	`, collectiveID, itemID).Scan(&v.ID, &v.StoreID, &v.Kind, &v.Title, &v.BackendKey, &v.ContentType, &v.SizeBytes, &v.URL, &created)
	if err != nil {
		return storeItemRow{}, "", err
	}
	v.CreatedAt = created.UTC().Format(time.RFC3339)
	return v, v.StoreID, nil
}

func (s pgxStoreStore) NativeContent(ctx context.Context, collectiveID, itemID, workspaceID string, ks keyEncryptor) ([]byte, storeItemRow, error) {
	var v storeItemRow
	var ct, iv []byte
	var created time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, store_id::text, kind, title, COALESCE(content_type,''),
		       COALESCE(size_bytes,0), content_encrypted, content_iv, created_at
		FROM store_items WHERE collective_id=$1 AND id=$2
	`, collectiveID, itemID).Scan(&v.ID, &v.StoreID, &v.Kind, &v.Title, &v.ContentType, &v.SizeBytes, &ct, &iv, &created)
	if err != nil {
		return nil, storeItemRow{}, err
	}
	v.CreatedAt = created.UTC().Format(time.RFC3339)
	if ct == nil || iv == nil {
		return nil, v, nil // no native bytes (e.g. an empty file)
	}
	plain, err := ks.Decrypt(ctx, workspaceID, ct, iv)
	if err != nil {
		return nil, storeItemRow{}, err
	}
	return plain, v, nil
}

func (s pgxStoreStore) DeleteItem(ctx context.Context, collectiveID, itemID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM store_items WHERE collective_id=$1 AND id=$2`, collectiveID, itemID)
	return err
}

// --- bindings ---------------------------------------------------------------

func (s pgxStoreStore) CreateBinding(ctx context.Context, collectiveID, storeID, itemID, grain, contextKind, contextID, createdBy string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO store_bindings (collective_id, store_id, item_id, grain, context_kind, context_id, created_by)
		VALUES ($1, $2, NULLIF($3,'')::uuid, $4, $5, $6, $7)
		RETURNING id::text
	`, collectiveID, storeID, itemID, grain, contextKind, contextID, createdBy).Scan(&id)
	return id, err
}

func (s pgxStoreStore) ListBindingsForStore(ctx context.Context, collectiveID, storeID string) ([]storeBindingRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, store_id::text, COALESCE(item_id::text,''), grain, context_kind, context_id, created_at
		FROM store_bindings WHERE collective_id=$1 AND store_id=$2
		ORDER BY created_at
	`, collectiveID, storeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanBindings(rows)
}

func (s pgxStoreStore) DeleteBinding(ctx context.Context, collectiveID, bindingID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM store_bindings WHERE collective_id=$1 AND id=$2`, collectiveID, bindingID)
	return err
}

func (s pgxStoreStore) BindingsForContext(ctx context.Context, collectiveID, contextKind, contextID string) ([]storeBindingRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, store_id::text, COALESCE(item_id::text,''), grain, context_kind, context_id, created_at
		FROM store_bindings WHERE collective_id=$1 AND context_kind=$2 AND context_id=$3
		ORDER BY created_at
	`, collectiveID, contextKind, contextID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanBindings(rows)
}

func (s pgxStoreStore) SkillPackagingStores(ctx context.Context, collectiveID, skillID string) ([]storeRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT st.id::text, st.workspace_id::text, st.backend, st.name, st.is_default,
		       COALESCE(st.repo,''), COALESCE(st.partner_integration_id::text,''),
		       (SELECT count(*) FROM store_items si WHERE si.store_id = st.id) AS item_count,
		       st.created_at
		FROM store_bindings sb
		JOIN stores st ON st.id = sb.store_id AND st.collective_id = sb.collective_id
		WHERE sb.collective_id = $1 AND sb.context_kind = 'skill'
		  AND sb.context_id = $2 AND sb.grain = 'store'
		ORDER BY sb.created_at
	`, collectiveID, skillID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []storeRow{}
	for rows.Next() {
		var v storeRow
		var created time.Time
		if err := rows.Scan(&v.ID, &v.WorkspaceID, &v.Backend, &v.Name, &v.IsDefault, &v.Repo, &v.PartnerIntegrationID, &v.ItemCount, &created); err != nil {
			return nil, err
		}
		v.CreatedAt = created.UTC().Format(time.RFC3339)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s pgxStoreStore) ContextsBoundToStore(ctx context.Context, collectiveID, storeID string) ([]contextRef, error) {
	return s.contexts(ctx, `SELECT DISTINCT context_kind, context_id FROM store_bindings WHERE collective_id=$1 AND store_id=$2`, collectiveID, storeID)
}

func (s pgxStoreStore) ContextsBoundToItem(ctx context.Context, collectiveID, itemID string) ([]contextRef, error) {
	return s.contexts(ctx, `SELECT DISTINCT context_kind, context_id FROM store_bindings WHERE collective_id=$1 AND item_id=$2`, collectiveID, itemID)
}

func (s pgxStoreStore) ContextsForOwner(ctx context.Context, collectiveID, ownerPartnerID string) ([]contextRef, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT sb.context_kind, sb.context_id
		FROM store_bindings sb
		JOIN stores st ON st.id = sb.store_id AND st.collective_id = sb.collective_id
		WHERE sb.collective_id = $1
		  AND EXISTS (
		    SELECT 1 FROM role_assignments ra
		    WHERE ra.scope_type = 'workspace' AND ra.scope_id = st.workspace_id
		      AND ra.partner_id = $2
		      AND ra.role_id = (SELECT id FROM roles WHERE slug = 'workspace.owner' AND collective_id IS NULL)
		  )
	`, collectiveID, ownerPartnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contextRef{}
	for rows.Next() {
		var c contextRef
		if err := rows.Scan(&c.Kind, &c.ID); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s pgxStoreStore) contexts(ctx context.Context, q, a1, a2 string) ([]contextRef, error) {
	rows, err := s.pool.Query(ctx, q, a1, a2)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contextRef{}
	for rows.Next() {
		var c contextRef
		if err := rows.Scan(&c.Kind, &c.ID); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Party resolution (IsProjectMemberStore + AskParties) moved to pgxPartyResolver
// in party_resolver.go (ADR-0084 — the central resolver). They were deleted here
// rather than left as a second path.

// usableStoreIntegration is true when a store's integration (pi) may be read
// with: collective-owned, or personal with an owner who is not deactivated
// (ADR-0144). Otherwise the credential queries find no row.
const usableStoreIntegration = `(pi.owner_scope = 'collective' OR EXISTS (
	SELECT 1 FROM partners p WHERE p.id = pi.partner_id AND p.deactivated_at IS NULL))`

func (s pgxStoreStore) GithubRepoCreds(ctx context.Context, collectiveID, storeID, workspaceID string, ks keyEncryptor) (string, string, error) {
	var repo string
	var ct, iv []byte
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(st.repo,''), pi.credentials_encrypted, pi.credentials_iv
		FROM stores st
		JOIN integrations pi ON pi.id = st.partner_integration_id
		WHERE st.collective_id=$1 AND st.id=$2
		  AND `+usableStoreIntegration+`
	`, collectiveID, storeID).Scan(&repo, &ct, &iv)
	if err != nil {
		return "", "", err
	}
	plain, err := ks.Decrypt(ctx, workspaceID, ct, iv)
	if err != nil {
		return "", "", err
	}
	// The gateway stores integration credentials as a JSON string map (the same
	// shape S3Creds reads); decode and take the token. A bare-string fallback
	// covers any pre-JSON dev rows.
	var m map[string]string
	if jsonErr := json.Unmarshal(plain, &m); jsonErr == nil {
		if t := m["token"]; t != "" {
			return t, repo, nil
		}
		return "", "", fmt.Errorf("github-repo integration credentials have no token field")
	}
	return string(plain), repo, nil
}

func (s pgxStoreStore) S3Creds(ctx context.Context, collectiveID, storeID, workspaceID string, ks keyEncryptor) (s3Creds, error) {
	var ct, iv []byte
	var repo string // s3: the store-level "bucket[/prefix]" container override
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(st.repo,''), pi.credentials_encrypted, pi.credentials_iv
		FROM stores st
		JOIN integrations pi ON pi.id = st.partner_integration_id
		WHERE st.collective_id=$1 AND st.id=$2
		  AND `+usableStoreIntegration+`
	`, collectiveID, storeID).Scan(&repo, &ct, &iv)
	if err != nil {
		return s3Creds{}, err
	}
	plain, err := ks.Decrypt(ctx, workspaceID, ct, iv)
	if err != nil {
		return s3Creds{}, err
	}
	// The gateway stores partner-integration credentials as a JSON string map
	// (endpoint_url/access_key/secret_key + optional default bucket/prefix/region).
	var m map[string]string
	if err := json.Unmarshal(plain, &m); err != nil {
		return s3Creds{}, err
	}
	creds := s3Creds{
		EndpointURL: m["endpoint_url"],
		AccessKey:   m["access_key"],
		SecretKey:   m["secret_key"],
		Bucket:      m["bucket"],
		Prefix:      m["prefix"],
		Region:      m["region"],
	}
	// The store's repo field carries a per-store "bucket[/prefix]" override so one
	// set of keys can back several stores at different buckets/prefixes (the github
	// backend uses repo the same way). When set it wins over the integration default.
	if bucket, prefix, ok := splitS3Container(repo); ok {
		creds.Bucket = bucket
		creds.Prefix = prefix
	}
	return creds, nil
}

// splitS3Container parses a store's repo override of the form "bucket" or
// "bucket/prefix/path" into (bucket, prefix). ok is false when no override is set.
func splitS3Container(repo string) (bucket, prefix string, ok bool) {
	repo = strings.Trim(repo, "/")
	if repo == "" {
		return "", "", false
	}
	if i := strings.IndexByte(repo, '/'); i >= 0 {
		return repo[:i], repo[i+1:], true
	}
	return repo, "", true
}

// --- scan helpers -----------------------------------------------------------

func scanItems(rows pgx.Rows) ([]storeItemRow, error) {
	out := []storeItemRow{}
	for rows.Next() {
		var v storeItemRow
		var created time.Time
		if err := rows.Scan(&v.ID, &v.StoreID, &v.Kind, &v.Title, &v.BackendKey, &v.ContentType, &v.SizeBytes, &v.URL, &created); err != nil {
			return nil, err
		}
		v.CreatedAt = created.UTC().Format(time.RFC3339)
		out = append(out, v)
	}
	return out, rows.Err()
}

func scanBindings(rows pgx.Rows) ([]storeBindingRow, error) {
	out := []storeBindingRow{}
	for rows.Next() {
		var v storeBindingRow
		var created time.Time
		if err := rows.Scan(&v.ID, &v.StoreID, &v.ItemID, &v.Grain, &v.ContextKind, &v.ContextID, &created); err != nil {
			return nil, err
		}
		v.CreatedAt = created.UTC().Format(time.RFC3339)
		out = append(out, v)
	}
	return out, rows.Err()
}
