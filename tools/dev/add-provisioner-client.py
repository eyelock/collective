#!/usr/bin/env python3
"""Add the collective-provisioner service-account client (realm-management:
manage-users) to a dev realm JSON, idempotently. Dev only — the prod realm
template carries the same client with a substituted secret.

Usage: add-provisioner-client.py <realm.json> <realm-slug>
"""
import json
import sys

path, slug = sys.argv[1], sys.argv[2]
with open(path) as f:
    realm = json.load(f)

client_id = "collective-provisioner"
secret = "dev-provisioner-secret"  # dev-only fixed secret, shared across an installation's realms
sa_user = f"service-account-{client_id}"

clients = realm.setdefault("clients", [])
if not any(c.get("clientId") == client_id for c in clients):
    clients.append({
        "clientId": client_id,
        "enabled": True,
        "protocol": "openid-connect",
        "publicClient": False,
        "secret": secret,
        "serviceAccountsEnabled": True,
        "standardFlowEnabled": False,
        "directAccessGrantsEnabled": False,
        # manage-users is the only role this account holds; fullScopeAllowed
        # surfaces exactly that role in the token (false → empty resource_access
        # → 403 on the admin API). Narrow because the grant itself is narrow.
        "fullScopeAllowed": True,
    })

users = realm.setdefault("users", [])
if not any(u.get("username") == sa_user for u in users):
    users.append({
        "username": sa_user,
        "enabled": True,
        "serviceAccountClientId": client_id,
        "clientRoles": {"realm-management": ["manage-users"]},
    })

with open(path, "w") as f:
    json.dump(realm, f, indent=2)
    f.write("\n")
print(f"ok: {path} now has {client_id} + {sa_user}")
