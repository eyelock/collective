-- +goose Up
-- Inbound stubs from unmapped external authors (ADR-0066 §stubs):
-- ticket_comments gains the same external-author escape hatch
-- discussion_messages already has — the one_author CHECK accepts
-- external-only authorship, so a GitHub commenter with no Partner mapping
-- lands as author_status='unmapped' instead of failing the insert.
ALTER TABLE ticket_comments ADD COLUMN author_external text;
ALTER TABLE ticket_comments ADD COLUMN author_status text NOT NULL DEFAULT 'mapped'
    CHECK (author_status IN ('mapped','unmapped'));
ALTER TABLE ticket_comments DROP CONSTRAINT ticket_comments_one_author;
ALTER TABLE ticket_comments ADD CONSTRAINT ticket_comments_one_author CHECK (
    (CASE WHEN author_partner IS NOT NULL THEN 1 ELSE 0 END +
     CASE WHEN author_agent   IS NOT NULL THEN 1 ELSE 0 END) <= 1
    AND (author_partner IS NOT NULL OR author_agent IS NOT NULL OR author_external IS NOT NULL)
);

-- +goose Down
ALTER TABLE ticket_comments DROP CONSTRAINT ticket_comments_one_author;
ALTER TABLE ticket_comments ADD CONSTRAINT ticket_comments_one_author CHECK (
    (CASE WHEN author_partner IS NOT NULL THEN 1 ELSE 0 END +
     CASE WHEN author_agent   IS NOT NULL THEN 1 ELSE 0 END) = 1);
ALTER TABLE ticket_comments DROP COLUMN author_status;
ALTER TABLE ticket_comments DROP COLUMN author_external;
