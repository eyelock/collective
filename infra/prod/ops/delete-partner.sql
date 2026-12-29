-- delete-partner.sql — interim, reviewed one-off for removing a member from a
-- collective until #288 ships a real offboarding path. NOT a substitute for it.
--
-- Safe by construction:
--   * one transaction, ON_ERROR_STOP — any unexpected no-cascade reference
--     aborts the WHOLE thing (nothing is deleted) and names the blocking table;
--   * DRY-RUN BY DEFAULT — rolls back and only prints the plan unless you pass
--     -v apply=yes;
--   * resolves the target by username/display_name within ONE collective (by
--     slug) and refuses if 0 or >1 partners match;
--   * only deletes a workspace the member SOLELY owns (skips shared ones).
--
-- It deletes the known no-cascade blockers (their records of external handles,
-- agents the member owns / in their workspace, invitations referencing them),
-- then the sole-owned workspace (cascading its scoped rows), then the partner
-- (role_assignments, contractor_profiles, sessions, etc. cascade).
--
-- External handles are left as the product's member purge leaves them: codes,
-- unproven links and email links are deleted; a proof made through an
-- integration is kept, ended, and names no member. Their tables arrive with
-- v0.9.4. The script runs with or without them, so it also works on a database
-- that has not had that upgrade.
--
-- Dry-run:  psql ... -v realm=c1 -v target=alex -f delete-partner.sql
-- Apply:    psql ... -v realm=c1 -v target=alex -v apply=yes -f delete-partner.sql

\set ON_ERROR_STOP on
\if :{?apply}
\else
\set apply no
\endif

BEGIN;

-- psql does NOT substitute :vars inside a dollar-quoted DO block, so pass them
-- through transaction-local settings the block reads via current_setting().
SELECT set_config('app.realm',  :'realm',  true),
       set_config('app.target', :'target', true);

DO $$
DECLARE
  v_slug  text := lower(current_setting('app.realm'));
  v_targ  text := lower(current_setting('app.target'));
  v_cid   uuid;
  pid     uuid;
  ndupes  int;
  cand    uuid[];
  wsids   uuid[] := '{}';
  ws      uuid;
  members int;
  r       record;
  n       bigint;
  d_ag bigint := 0; d_ws bigint := 0; d_inv bigint := 0; d_p bigint := 0;
  d_code bigint := 0; d_link bigint := 0; k_proof bigint := 0;
BEGIN
  SELECT id INTO v_cid FROM collectives WHERE lower(slug) = v_slug;
  IF v_cid IS NULL THEN
    RAISE EXCEPTION 'no collective with slug=%', v_slug;
  END IF;

  SELECT count(*) INTO ndupes FROM partners
   WHERE collective_id = v_cid
     AND (lower(username) = v_targ OR lower(display_name) = v_targ);
  IF ndupes = 0 THEN
    RAISE EXCEPTION 'no partner matching %/% ', v_slug, v_targ;
  ELSIF ndupes > 1 THEN
    RAISE EXCEPTION '% partners match %/% — refusing (use a unique handle)',
      ndupes, v_slug, v_targ;
  END IF;

  SELECT id INTO pid FROM partners
   WHERE collective_id = v_cid
     AND (lower(username) = v_targ OR lower(display_name) = v_targ);
  RAISE NOTICE 'target: partner % (%/%)', pid, v_slug, v_targ;

  -- Full footprint: every partner-FK table that has rows for this partner.
  RAISE NOTICE '--- partner-FK footprint (table.col on_delete -> rows) ---';
  FOR r IN
    SELECT conrelid::regclass AS tbl, a.attname AS col, c.confdeltype AS d
      FROM pg_constraint c
      JOIN pg_attribute a
        ON a.attrelid = c.conrelid AND a.attnum = ANY (c.conkey)
     WHERE c.confrelid = 'partners'::regclass AND c.contype = 'f'
  LOOP
    EXECUTE format('SELECT count(*) FROM %s WHERE %I = $1', r.tbl, r.col)
      INTO n USING pid;
    IF n > 0 THEN
      RAISE NOTICE '  %.% (on_delete=%) -> % row(s)', r.tbl, r.col, r.d, n;
    END IF;
  END LOOP;

  -- Workspaces this member has a role in; the sole-member guard below keeps any
  -- shared one (e.g. an associate's introducer workspace) and only deletes a
  -- workspace this member solely owns.
  SELECT array_agg(DISTINCT scope_id) INTO cand
    FROM role_assignments
   WHERE partner_id = pid AND scope_type = 'workspace';
  IF cand IS NOT NULL THEN
    FOREACH ws IN ARRAY cand LOOP
      SELECT count(DISTINCT partner_id) INTO members
        FROM role_assignments
       WHERE scope_type = 'workspace' AND scope_id = ws;
      IF members <= 1 THEN
        wsids := wsids || ws;
      ELSE
        RAISE NOTICE 'keeping shared workspace % (% member(s))', ws, members;
      END IF;
    END LOOP;
  END IF;
  RAISE NOTICE 'sole-owned workspaces to delete: %', wsids;

  -- Delete no-cascade blockers, then workspace (cascades scoped rows), then partner.
  -- External handles first: the same statements, in the same order, as the
  -- product's member purge (clearExternalIdentities in services/registry).
  IF to_regclass('external_identities') IS NOT NULL THEN
    DELETE FROM external_identity_challenges
     WHERE collective_id = v_cid AND partner_id = pid;
    GET DIAGNOSTICS d_code = ROW_COUNT;

    DELETE FROM external_identities
     WHERE collective_id = v_cid AND partner_id = pid
       AND (proven_at IS NULL OR adapter = 'email');
    GET DIAGNOSTICS d_link = ROW_COUNT;

    UPDATE external_identities
       SET partner_id = NULL,
           ended_at   = COALESCE(ended_at, now()),
           end_reason = COALESCE(end_reason, 'purged')
     WHERE collective_id = v_cid AND partner_id = pid;
    GET DIAGNOSTICS k_proof = ROW_COUNT;

    RAISE NOTICE 'handle records: codes deleted=%  links deleted=%  proofs kept with no member=%',
      d_code, d_link, k_proof;
  END IF;

  DELETE FROM agents
   WHERE owner_partner = pid OR workspace_id = ANY (wsids);
  GET DIAGNOSTICS d_ag = ROW_COUNT;

  DELETE FROM workspaces WHERE id = ANY (wsids);
  GET DIAGNOSTICS d_ws = ROW_COUNT;

  DELETE FROM invitations
   WHERE accepted_partner_id = pid OR inviter_partner_id = pid;
  GET DIAGNOSTICS d_inv = ROW_COUNT;

  DELETE FROM partners WHERE id = pid;
  GET DIAGNOSTICS d_p = ROW_COUNT;

  RAISE NOTICE 'DELETED  agents=%  workspaces=%  invitations=%  partner=%',
    d_ag, d_ws, d_inv, d_p;
END $$;

\if :apply
\echo '>>> apply=yes : COMMIT'
COMMIT;
\else
\echo '>>> dry-run : ROLLBACK (re-run with -v apply=yes to actually delete)'
ROLLBACK;
\endif
