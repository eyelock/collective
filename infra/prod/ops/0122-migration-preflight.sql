-- 0122-migration-preflight.sql — de-risk the ADR-0122 clean-replace migration
-- (20260621221122_notification_routing_one_model.sql).
--
-- The migration is FIX-FORWARD-ONLY: once it runs it drops `channels` +
-- `notifications.recipient_partner`, with no real rollback. This script PREVIEWS
-- its data impact WITHOUT mutating anything, so you know before you deploy:
--   1. which collectives lack a designated email sender (→ their email routes
--      migrate DISABLED → email notifications stop until a carrier is set), and
--   2. how many Slack channels migrate disabled (→ those partners re-enroll).
--
-- USAGE (read-only — safe against live prod, or a restored backup copy):
--   psql "$DATABASE_URL" -f infra/prod/ops/0122-migration-preflight.sql
--
-- It reads the CURRENT (pre-migration) schema (expects `channels` to exist).
-- After deploy, run the POST-MIGRATION VERIFY block at the bottom instead.

\echo '=== 1. Designated email sender per collective (0 = email routes migrate DISABLED) ==='
SELECT col.slug,
       count(i.id) AS designated_email_senders
FROM collectives col
LEFT JOIN integrations i
  ON i.collective_id = col.id
 AND i.adapter_type = 'email'
 AND i.owner_scope = 'collective'
 AND i.meta->>'is_notification_sender' = 'true'
GROUP BY col.slug
ORDER BY col.slug;

\echo '=== 2. Existing channels by collective + type (web is dropped; github → identity only) ==='
SELECT col.slug, c.channel_type, count(*) AS rows
FROM channels c
JOIN collectives col ON col.id = c.collective_id
GROUP BY col.slug, c.channel_type
ORDER BY col.slug, c.channel_type;

\echo '=== 3. Delivery-route outcome preview (what enabled/disabled each channel becomes) ==='
SELECT
  CASE
    WHEN c.channel_type = 'slack' THEN 'slack  → DISABLED (no inferable carrier — re-enroll)'
    WHEN c.channel_type = 'email' AND c.enabled AND EXISTS (
      SELECT 1 FROM integrations i
      WHERE i.collective_id = c.collective_id AND i.adapter_type = 'email'
        AND i.owner_scope = 'collective' AND i.meta->>'is_notification_sender' = 'true'
    ) THEN 'email  → enabled (carrier = designated sender)'
    ELSE 'email  → DISABLED (no designated sender, or was already disabled)'
  END AS outcome,
  count(*) AS routes
FROM channels c
WHERE c.channel_type IN ('email','slack')
GROUP BY 1
ORDER BY 1;

\echo '=== 4. Identity links that will be created (inbound attribution: email/slack/github) ==='
SELECT c.channel_type AS adapter, count(*) AS identity_links
FROM channels c
WHERE c.channel_type IN ('email','slack','github')
GROUP BY c.channel_type
ORDER BY 1;

\echo '=== 5. Web channels dropped + notifications repointed (recipient_partner → recipient_id) ==='
SELECT
  (SELECT count(*) FROM channels WHERE channel_type = 'web') AS web_channels_dropped,
  (SELECT count(*) FROM notifications)                       AS notifications_repointed;

\echo '=== 6. HEADLINE — who is affected ==='
SELECT
  (SELECT count(*) FROM channels WHERE channel_type = 'slack') AS slack_routes_need_reenroll,
  (SELECT count(*) FROM channels c
     WHERE c.channel_type = 'email' AND NOT EXISTS (
       SELECT 1 FROM integrations i
       WHERE i.collective_id = c.collective_id AND i.adapter_type = 'email'
         AND i.owner_scope = 'collective' AND i.meta->>'is_notification_sender' = 'true'
     )) AS email_routes_disabled_no_sender;

\echo ''
\echo 'GO/NO-GO: if (6) shows email_routes_disabled_no_sender > 0, designate an email'
\echo 'sender for those collectives BEFORE deploy, or accept that email delivery is off'
\echo 'until one is set. slack_routes_need_reenroll partners must re-add Slack delivery.'

-- ===========================================================================
-- POST-MIGRATION VERIFY (run AFTER deploy — the schema above is gone by then):
--
--   SELECT adapter,
--          count(*) AS routes,
--          count(*) FILTER (WHERE enabled AND integration_id IS NOT NULL) AS live,
--          count(*) FILTER (WHERE NOT enabled OR integration_id IS NULL)  AS disabled
--   FROM delivery_routes GROUP BY adapter ORDER BY adapter;
--
--   SELECT adapter, count(*) AS identity_links FROM identity_links GROUP BY adapter ORDER BY adapter;
--
--   SELECT recipient_kind, count(*) FROM notifications GROUP BY recipient_kind;
--   -- expect all 'partner' (no collective notifications this slice)
--
--   -- A live email route should deliver: pick one, then from the web/CLI hit
--   --   POST /v1/delivery-routes/<id>/test  and confirm channel_deliveries → 'ok'.
-- ===========================================================================
