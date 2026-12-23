<!-- audience: operator -->
# Incident response

Indexed by **what you observe**, because during an incident the question is
"which service?" — not "I already know which service." Start at the hub if you're
unsure; jump straight to a deep-dive if the symptom is unambiguous.

| You see… | Go to |
|---|---|
| Box is up but acting wrong, and you're not sure which service | **[service-down.md](service-down.md)** ← start here |
| Disk near/at 100%, Postgres crashed or won't start | [disk-full.md](disk-full.md) |
| Logins failing, 401s across the whole app | [auth-login.md](auth-login.md) *(stub)* |
| Usage or notifications not updating | [pipeline-stalled.md](pipeline-stalled.md) *(stub)* |

## How this family is organised

The **hub** (`service-down.md`) gets you from "something's wrong" to "it's _this_
service, for _this_ reason" in one screen, then hands off. A symptom earns its own
**deep-dive file** only when the diagnosis is a real multi-step decision tree
(disk-full already is). Everything shallower lives as a row in the hub's
per-service table — we don't keep thin per-service files that all just say "check
the logs."

Deep-dives are named by **symptom**, not by service (`disk-full.md`, not
`postgres.md`) — a Postgres crash and a disk alarm are the same incident seen from
two angles, and the operator arrives with the symptom.
