#!/usr/bin/env bash
# suggest-security-audit — after_tool hook for Edit/Write invocations.
#
# When the just-edited file is on the security-sensitive list
# (auth, ACLs, OIDC, RBAC, schema), emits a suggestion on stdout
# to invoke @security-audit in targeted mode against that file.
# Non-blocking — always exits 0.
#
# Sensitive surface (kept in sync with security-audit.md agent):
#   services/gateway/auth.go              JWT validation
#   services/registry/agent_acls*.go      ACL writes, audit, preview
#   services/registry/rbac*.go            HasPermission, role_assignments
#   services/web/{main,auth_oidc,session,cookies}.go  OIDC + PKCE + sessions + cookies
#   tools/migrate/migrations/*.sql        tenant scoping invariants (schema)
set -uo pipefail

input=$(cat)
file_path=$(echo "$input" | python3 -c '
import json, sys
d = json.load(sys.stdin)
ti = d.get("tool_input", {})
# Edit + Write both use "file_path"
print(ti.get("file_path", ""))
' 2>/dev/null || true)

[ -z "$file_path" ] && exit 0

# Strip leading project path if present to normalise for matching.
rel="${file_path##*/eyelock/collective/}"

case "$rel" in
  services/gateway/auth.go \
  | services/registry/agent_acls*.go \
  | services/registry/rbac*.go \
  | services/web/main.go \
  | services/web/auth_oidc.go \
  | services/web/session.go \
  | services/web/cookies.go \
  | tools/migrate/migrations/*.sql)
    cat <<EOF
HINT: \`$rel\` is on the security-sensitive list. Consider invoking the
@security-audit sub-agent in targeted mode against just that file:

  - confirms ADR-0014 invariants (collective_id scoping in SQL)
  - confirms ADR-0015 invariants (HasPermission slugs, not role names)
  - confirms ADR-0019 invariants (acl_changes snapshot writes)
  - JWT / OIDC / PKCE checks where applicable

This is a fast check (single file, ~10s) — proportionate to the risk
of touching sensitive code.
EOF
    ;;
esac

exit 0
