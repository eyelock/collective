-- +goose Up
-- ADR-0079: the Store spine — workspace-owned, plural, adapter-backed stores with
-- context bindings. Three tables: stores (the named containers), store_items
-- (files + links), store_bindings (store->context and item->conversation grains).
--
-- Native item bytes reuse the ADR-0062 per-workspace AES-256-GCM substrate
-- (libs/skills + workspace_keys): content_encrypted/content_iv are the same
-- bytes-at-rest model as skill bodies. github-repo items carry no bytes — the
-- partner's repo is the store of record (read/reference, ADR-0070 creds).

-- stores: workspace-owned, named, plural. backend selects the adapter.
-- partner_integration_id anchors a github-repo store to the owner's creds
-- (nullable: native stores need none). Composite-FK to workspace per ADR-0067.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS stores (
  id                     UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id          UUID        NOT NULL REFERENCES collectives(id),
  workspace_id           UUID        NOT NULL,
  backend                TEXT        NOT NULL DEFAULT 'native'
                         CHECK (backend IN ('native','github-repo')),
  name                   TEXT        NOT NULL,
  is_default             BOOLEAN     NOT NULL DEFAULT false,  -- the auto-created "General"
  -- github-repo backing: the owner's registered integration + the repo container.
  -- Both NULL for native stores; both required for github-repo (enforced in the app
  -- layer at create time, mirroring partner_integrations' service-layer validation).
  partner_integration_id UUID        REFERENCES partner_integrations(id),
  repo                   TEXT,                                -- "{owner}/{repo}" for github-repo
  created_by             UUID        NOT NULL,
  created_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT stores_workspace_fkey
    FOREIGN KEY (collective_id, workspace_id) REFERENCES workspaces (collective_id, id) ON DELETE CASCADE,
  -- store names are unique within a workspace (a partner picks a store by name).
  CONSTRAINT stores_workspace_name_key UNIQUE (workspace_id, name)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_stores_workspace ON stores (workspace_id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_stores_collective ON stores (collective_id);
-- +goose StatementEnd
-- one default ("General") store per workspace.
-- +goose StatementBegin
CREATE UNIQUE INDEX IF NOT EXISTS idx_stores_one_default
  ON stores (workspace_id) WHERE is_default;
-- +goose StatementEnd
-- stores addressed (collective_id, id) by store_items / store_bindings.
-- +goose StatementBegin
ALTER TABLE stores ADD CONSTRAINT stores_cid_id_key UNIQUE (collective_id, id);
-- +goose StatementEnd

-- store_items: a file or a link inside a store.
--   kind=file: native -> content_encrypted/content_iv hold the workspace-encrypted
--              bytes (size_bytes is the plaintext length, app-capped ~25MB);
--              github-repo -> bytes live in the partner's repo, both columns NULL,
--              backend_key is the repo path.
--   kind=link: url + title, no bytes, backend-independent.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS store_items (
  id                UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id     UUID        NOT NULL REFERENCES collectives(id),
  store_id          UUID        NOT NULL,
  kind              TEXT        NOT NULL CHECK (kind IN ('file','link')),
  title             TEXT        NOT NULL,
  -- file fields
  backend_key       TEXT,                       -- adapter-meaningful key (native: filename; github-repo: repo path)
  content_type      TEXT,                       -- MIME, files only
  size_bytes        BIGINT,                     -- plaintext length, files only
  content_encrypted BYTEA,                      -- native file bytes (AES-256-GCM, workspace key); NULL for link + github-repo
  content_iv        BYTEA,                      -- 12-byte GCM nonce; paired with content_encrypted
  -- link fields
  url               TEXT,                       -- links only
  created_by        UUID        NOT NULL,
  created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT store_items_store_fkey
    FOREIGN KEY (collective_id, store_id) REFERENCES stores (collective_id, id) ON DELETE CASCADE,
  -- shape invariants: a link has a url and no file fields; a file has neither url
  -- nor (for native) bytes-without-iv. Native bytes come as an encrypted+iv pair.
  CONSTRAINT store_items_kind_shape CHECK (
    (kind = 'link' AND url IS NOT NULL AND content_encrypted IS NULL AND content_iv IS NULL)
    OR
    (kind = 'file' AND url IS NULL AND (content_encrypted IS NULL) = (content_iv IS NULL))
  )
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_store_items_store ON store_items (store_id, created_at DESC);
-- +goose StatementEnd
-- store_items addressed (collective_id, id) by item->conversation bindings.
-- +goose StatementBegin
ALTER TABLE store_items ADD CONSTRAINT store_items_cid_id_key UNIQUE (collective_id, id);
-- +goose StatementEnd

-- store_bindings: one model, two grains, discriminated by grain.
--   grain='store':  whole store bound to a context (collaboration|project) -> all its
--                   items become live-readable to that context's parties (Slack-style).
--                   item_id is NULL.
--   grain='item':   a single item referenced into a conversation context. item_id set.
-- context_kind+context_id is a polymorphic reference (the ADR-0073 tickets pattern):
-- a 'project' resolves via project membership; a 'collaboration' (an interactions ask)
-- resolves to {caller_partner, owner_partner}. No single FK — the rungs live in
-- different tables. The pair carries the context the platform party-resolves against.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS store_bindings (
  id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id UUID        NOT NULL REFERENCES collectives(id),
  store_id      UUID        NOT NULL,
  item_id       UUID,                            -- set iff grain='item'
  grain         TEXT        NOT NULL CHECK (grain IN ('store','item')),
  context_kind  TEXT        NOT NULL CHECK (context_kind IN ('collaboration','project')),
  context_id    TEXT        NOT NULL,            -- TEXT: a collaboration id varies by rung (ADR-0074)
  created_by    UUID        NOT NULL,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT store_bindings_store_fkey
    FOREIGN KEY (collective_id, store_id) REFERENCES stores (collective_id, id) ON DELETE CASCADE,
  CONSTRAINT store_bindings_item_fkey
    FOREIGN KEY (collective_id, item_id) REFERENCES store_items (collective_id, id) ON DELETE CASCADE,
  -- grain invariant: store-grain has no item; item-grain names one.
  CONSTRAINT store_bindings_grain_shape CHECK (
    (grain = 'store' AND item_id IS NULL) OR (grain = 'item' AND item_id IS NOT NULL)
  )
);
-- +goose StatementEnd
-- a store binds to a given context once; an item references a given context once.
-- +goose StatementBegin
CREATE UNIQUE INDEX IF NOT EXISTS idx_store_bindings_store_ctx
  ON store_bindings (store_id, context_kind, context_id) WHERE grain = 'store';
-- +goose StatementEnd
-- +goose StatementBegin
CREATE UNIQUE INDEX IF NOT EXISTS idx_store_bindings_item_ctx
  ON store_bindings (item_id, context_kind, context_id) WHERE grain = 'item';
-- +goose StatementEnd
-- the read used by party-guarded visibility: bindings touching a context.
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_store_bindings_context
  ON store_bindings (collective_id, context_kind, context_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS store_bindings;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS store_items;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS stores;
-- +goose StatementEnd
