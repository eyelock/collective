-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0133 §4 / Skills IDE S8 (#349) — internal collective marketplace.
--
-- Browse other Partners' listed skills within the same collective, request an
-- install, owner approves (ADR-0109's offer/approve shape, applied at skill
-- grain instead of agent grain), then the request is fulfilled by COPYING the
-- skill body (re-encrypted under the destination workspace's key) into the
-- requester's chosen plugin. This is a copy, not a live reference or an
-- ownership transfer — the source skill and its owner are unaffected.
--
-- listed_at is the owner's opt-in flag (NULL = not in the marketplace).
-- imported_from_skill_id/imported_grade/imported_at are provenance on the
-- COPY: a display-only "installed from X, was graded Y at import" badge —
-- deliberately not a live link, so it never creates a stale-grade dependency
-- on the source skill.
------------------------------------------------------------------------------

ALTER TABLE skills ADD COLUMN IF NOT EXISTS listed_at TIMESTAMPTZ;
ALTER TABLE skills ADD COLUMN IF NOT EXISTS imported_from_skill_id UUID REFERENCES skills(id) ON DELETE SET NULL;
ALTER TABLE skills ADD COLUMN IF NOT EXISTS imported_grade TEXT NOT NULL DEFAULT '';
ALTER TABLE skills ADD COLUMN IF NOT EXISTS imported_at TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_skills_listed ON skills (collective_id) WHERE listed_at IS NOT NULL;

CREATE TABLE skill_install_requests (
  id                 UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id      UUID        NOT NULL REFERENCES collectives(id) ON DELETE CASCADE,
  source_skill_id    UUID        NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
  requester_id       UUID        NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  dest_plugin_id     UUID        NOT NULL REFERENCES plugins(id) ON DELETE CASCADE,
  -- pending/approved/declined mirrors agent_nominations (ADR-0109). installed
  -- is a distinct terminal state from approved so a request that was approved
  -- but failed the copy step (e.g. crypto error) is visibly not done.
  status             TEXT        NOT NULL DEFAULT 'pending'
                     CHECK (status IN ('pending', 'approved', 'declined', 'installed', 'failed')),
  installed_skill_id UUID        REFERENCES skills(id) ON DELETE SET NULL,
  decided_by         UUID        REFERENCES partners(id) ON DELETE SET NULL,
  created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
  decided_at         TIMESTAMPTZ
);

CREATE INDEX idx_skill_install_requests_source ON skill_install_requests (source_skill_id, status);
CREATE INDEX idx_skill_install_requests_requester ON skill_install_requests (requester_id, status);

-- At most one open request per (source skill, destination plugin) pair — a
-- Partner re-requesting the same install while it's still pending is a no-op
-- collision, same discipline as uniq_agent_nominations_pending.
CREATE UNIQUE INDEX uniq_skill_install_requests_pending
  ON skill_install_requests (source_skill_id, dest_plugin_id) WHERE status = 'pending';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS skill_install_requests;
DROP INDEX IF EXISTS idx_skills_listed;
ALTER TABLE skills
  DROP COLUMN IF EXISTS imported_at,
  DROP COLUMN IF EXISTS imported_grade,
  DROP COLUMN IF EXISTS imported_from_skill_id,
  DROP COLUMN IF EXISTS listed_at;
-- +goose StatementEnd
