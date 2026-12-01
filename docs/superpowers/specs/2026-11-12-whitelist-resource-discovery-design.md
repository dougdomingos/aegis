# Whitelist Resource Discovery (Issue #32)

## Intent and Why

Real-infrastructure tests showed that under a WHITELIST policy, allowed sites
render as unstyled HTML. The Sentinel's embedded DNS plugin
(`internal/sentinel/filtering/dnsserver/plugin.go`) resolves only names that
are a listed domain or a subdomain of one. Modern pages load CSS, JS, fonts and
images from third-party hosts (CDNs, font hosts, asset domains). Those lookups
get `REFUSED`, their IPs never reach the `aegis_resolved` nft sets, and the
page breaks.

A whitelist must let users browse the allowed sites without problems while
denying everything else. Teachers must not have to find and list each site's
helper domains by hand. Aegis must work them out.

The Orchestrator does this by **pre-discovering** each whitelisted site's
resource domains. It loads the site in headless Chromium, records the hosts
the page contacts, and ships them to Sentinels as extra DOMAIN rules inside
the normal policy package.

## Goals

- For every DOMAIN rule in a WHITELIST policy, discover the hostnames the site
  loads resources from and allow them on every machine enforcing the policy.
- Discover using a real browser engine, so resources injected by JavaScript are
  caught as well.
- Cover more than the landing page: the front page plus a bounded set of
  same-site links (depth 1).
- Apply discovered domains automatically, with no admin action needed for
  pages to work.
- Let admins see the discovered domains of each rule and exclude unwanted ones
  (ads, trackers, social widgets). An exclusion survives later refreshes.
- Keep discoveries fresh with a periodic refresh, because sites change their
  CDNs.
- Require no Sentinel change. Derived domains reach the Sentinel as ordinary
  DOMAIN rules in the existing wire format.

## Non-goals

- Pages behind a login, or reachable only after user interaction (form posts,
  clicks). Discovery sees what an anonymous visitor's browser loads.
- Resources requested by raw IP literal. These would need IP rules. Discovery
  ignores them.
- Discovery for BLACKLIST policies. They already allow everything not listed.
- Built-in ad/tracker denylists. Admins prune by hand.
- Restoring an excluded domain through the API. Deleting and re-creating the
  parent rule resets its exclusions.
- A UI. This feature is API only.

## Anti-goals

- **Leaking access through heuristics.** Nothing is allowed on the strength of
  timing or "looked up near a whitelisted name". Every allowed name traces back
  to a teacher rule and a recorded discovery.
- **Discovery blocking or failing rule writes.** Creating or updating a rule
  never waits on Chromium. A discovery failure never rejects or rolls back the
  rule.
- **Chromium destabilizing the Orchestrator.** A hung or crashed browser must
  not stall the API, the propagation service, or other discoveries.
- **Re-adding what an admin excluded.** A refresh must respect exclusions.
- **Changing the propagation wire format, or the Sentinel.**

## Constraints

- Go 1.26.5, module `dougdomingos.com/aegis`. Follow the layered architecture
  and test conventions in AGENTS.md: Store, then Service, then Handler.
  Interfaces are owned by their consumers. Use the `Entity*` naming.
- Existing migrations must not change. New schema goes in new single-purpose
  SQL files (`009_…`, `010_…`).
- The Orchestrator host needs outbound HTTP(S) to the whitelisted sites. Labs
  where the Orchestrator has no internet access cannot use discovery, and their
  whitelists behave as they do today.
- The Orchestrator container (`packaging/orchestrator/Dockerfile`, Alpine 3.22,
  non-root user `aegis`) gains a Chromium dependency.
- Any rule change bumps the policy version inside the store transaction
  (`internal/orchestrator/store/rule_store.go`, `queryBumpPolicyVersion`). The
  Sentinel uses the version to decide whether a package is new. Derived-rule
  changes must do the same.
- Derived values must pass `internal/common/rules.Validate` as DOMAIN rules.
  The Sentinel re-validates every rule and nacks the whole package on failure.

## Design

### Data model

Two new tables, each in its own migration.

`009_create_derived_rule_table.sql`

```sql
CREATE TABLE IF NOT EXISTS derived_rules (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	rule_id INTEGER NOT NULL REFERENCES rules(id) ON DELETE CASCADE,
	value TEXT NOT NULL,
	excluded INTEGER NOT NULL DEFAULT 0,
	discovered_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE (rule_id, value)
);
```

`010_create_rule_discovery_table.sql`

```sql
CREATE TABLE IF NOT EXISTS rule_discoveries (
	rule_id INTEGER PRIMARY KEY REFERENCES rules(id) ON DELETE CASCADE,
	status TEXT NOT NULL,            -- PENDING | SUCCEEDED | FAILED
	last_run_at DATETIME,
	last_error TEXT
);
```

Domain entities live in `internal/orchestrator/domain/derived_rule.go`:

- `DerivedRule`: `ID`, `RuleID`, `Value`, `Excluded`, `DiscoveredAt`.
- `RuleDiscovery`: `RuleID`, `Status`, `LastRunAt`, `LastError`.
- `DerivedRuleStore` interface:
  - `ReplaceForRule(ctx, ruleID, values []string) (changed bool, err error)`:
    inside one transaction, it inserts new values, deletes non-excluded values
    that are no longer present, keeps excluded rows, and bumps the owning
    policy's version only when the effective (non-excluded) set changed.
  - `ListByRule(ctx, ruleID)`.
  - `ListActiveByPolicy(ctx, policyID)`: returns non-excluded rows, used by the
    snapshot.
  - `Exclude(ctx, id)`: sets `excluded = 1` and bumps the policy version.
  - `GetDiscovery` / `SaveDiscovery` for the status row.
  - `ListStaleDiscoveries(ctx, olderThan)`: returns DOMAIN rules of WHITELIST
    policies whose discovery is missing, FAILED, or older than the refresh
    interval.

The `derived_rules` table stays separate from `rules`, so teacher rules,
their API, and the "last rule of a linked policy" guard are untouched.

### Discovery engine

Interface, declared by its consumer in the `service` package:

```go
// Discoverer loads a site and reports the hostnames its pages contact.
type Discoverer interface {
	// Discover visits the site of the given domain and returns every
	// hostname requested while loading it.
	Discover(ctx context.Context, domain string) ([]string, error)
}
```

The implementation, in `internal/orchestrator/infra/discovery/` (I/O lives in
infra), uses `github.com/chromedp/chromedp`:

1. Load `https://<domain>/`. If that fails, try `http://<domain>/`.
2. Listen to `network.EventRequestWillBeSent` and record the host of every
   request, including redirects and sub-frames.
3. After the load event, wait a short idle window so late, JS-driven requests
   land.
4. Collect same-site `<a href>` links. Same-site means the host equals the
   domain or is a subdomain of it. Visit up to N of them, depth 1, the same
   way.
5. Return the union of hosts.

**Private destinations are blocked** (user's decision). Every connection
Chromium opens goes through the filtering proxy described below. The proxy
resolves each host and refuses the connection when any resolved address is
private (RFC1918 / IPv6 ULA), loopback, link-local, or unspecified. Aborted
hosts are not returned. If the rule's own domain resolves to such an address,
the run fails with a clear error (status FAILED). Admins whitelisting internal
sites add those helper domains by hand. This stops a rule from making the
Orchestrator probe its own network.

**Enforcement point: an in-process filtering proxy** (user's decision, made
after the Task 4 review). Request interception alone does not see WebSocket
handshakes, WebRTC, or `<link rel=preconnect>` socket opens. So Chromium is
forced through a small Go forward proxy that the discoverer starts per run on
loopback (`--proxy-server`, with `--proxy-bypass-list=<-loopback>` so loopback
is proxied too). The proxy:

- handles plain HTTP and `CONNECT` (HTTPS and WebSocket);
- resolves each host, refuses the connection when any resolved address is
  not public, and dials only the checked IP, which also closes the DNS
  rebinding race;
- records each permitted host.

QUIC is disabled. WebRTC is limited to proxied connections
(`--force-webrtc-ip-handling-policy=disable_non_proxied_udp`).

**Sandbox** (user's decision): Chromium runs with `--no-sandbox`, because its
sandbox cannot start as a non-root user in a container without user
namespaces. This is an accepted risk: a renderer exploit on a whitelisted site
would run code inside the Orchestrator container. Sites are chosen by admins,
and the egress proxy limits network reach. This risk is documented in the
Dockerfile comment.

Bounds are configurable, with defaults that are the builder's call: link
limit about 10, per-page timeout, idle window, and total timeout per rule. The
browser is started per run, or pooled, and killed on timeout. It must never
outlive its context.

### Normalizing results (service)

`DiscoveryService` turns raw hosts into derived values:

- Lowercase them, strip ports, and drop a trailing dot.
- Drop IP literals, `localhost`, and anything that fails `rules.Validate` as a
  DOMAIN.
- Drop hosts covered by the parent rule's own domain (suffix match, the same
  semantics as the Sentinel plugin). Hosts covered by *other* teacher rules of
  the policy are **kept** in storage. Cross-rule deduplication happens at
  snapshot time (see Snapshot merge), so deleting or editing a sibling rule
  never leaves another rule's page broken until the next refresh.
- Store exact hostnames (`fonts.gstatic.com`), not registrable domains. This is
  stricter, and the Sentinel's suffix match already covers deeper subdomains.

### Triggers and scheduling

`DiscoveryService` owns a small worker queue, with concurrency set by config
and a default of 1–2:

- **On rule write.** `RuleService.CreateRule` and `UpdateRule` call
  `scheduler.ScheduleDiscovery(ctx, ruleID)` when the rule is DOMAIN and its
  policy is WHITELIST. This goes through a nil-able interface declared in
  `service`, like the existing `PropagationNotifier`. The rule row is
  committed and the API responds before discovery runs.
- **Value change wipes the old set.** When `UpdateRule` changes a DOMAIN
  rule's value, the same store transaction deletes all of that rule's
  `derived_rules` rows (exclusions included) and resets its
  `rule_discoveries` row to PENDING. The version bump that `Update` already
  does covers it. The old site's hosts are never shipped for the new value,
  even if the new discovery fails. This needs a new store hook, e.g.
  `RuleStore.Update` clearing derived rows when `value` changes, or a
  `DerivedRuleStore.ClearForRule` called inside the same transaction.
- **Periodic refresh.** A ticker (default every 15 min, configurable) calls
  `ListStaleDiscoveries` and enqueues what it returns:
  - SUCCEEDED rows older than `AEGIS_DISCOVERY_REFRESH` (24h);
  - FAILED rows whose `last_run_at` is older than a retry backoff (default
    1h), so a dead site is not hammered every tick;
  - PENDING rows older than twice the per-rule timeout (a run interrupted by
    a crash or restart);
  - DOMAIN rules of WHITELIST policies with no discovery row at all.

  On Orchestrator start, the first tick runs immediately and catches up rules
  that were never discovered, including DOMAIN rules created before this
  feature shipped. A run sets the row to PENDING with `last_run_at = now`
  when it starts.
- **On demand.** `POST /policies/{policyID}/rules/{ruleID}/discover` enqueues
  the rule, for example after a site was down. It responds `202 Accepted`.
- Duplicate enqueues of a rule that is already queued are dropped. An enqueue
  of a rule that is running queues one rerun after the run finishes.

When a run finishes:

- **Success:** `ReplaceForRule`, then save the status as SUCCEEDED. If the set
  changed, call `notifier.NotifyPolicy(policyID)`.
- **Failure:** save the status as FAILED with the error. Keep the previous
  derived set, so a temporary outage does not break working pages.
- **Superseded:** the rule's value changed while the run was in flight. Save
  nothing (no derived rows, no status) and do not notify. A schedule received
  while the rule was running queues one rerun for the new value.

### Snapshot merge

In `PropagationService.buildMessage`
(`internal/orchestrator/service/propagation_service.go`), after the teacher
rules are loaded:

- If the policy is WHITELIST, append `ListActiveByPolicy(policy.ID)` as
  `propagation.Rule{Type: "DOMAIN", Value: v}`. Deduplicate across parent
  rules, and drop any derived value covered (suffix match) by a teacher
  DOMAIN rule of the policy.
- The merge always uses the stored rows, whether discovery is enabled or not.
  Turning discovery off stops new runs. It does not change what is shipped.
- Teacher rules alone still decide the "no rules, so revoke" case. Derived
  rules never keep an otherwise empty policy alive.

Neither the Sentinel nor the wire format changes. Derived DOMAIN names flow
through the existing DNS whitelist and `onResolve`, then into the
`aegis_resolved` sets.

### API

The routes nest under the existing rule route
(`internal/orchestrator/api/handler/rule_handler.go`):

| Method | Path | Behavior |
| ------ | ---- | -------- |
| `GET` | `/policies/{policyID}/rules/{ruleID}/derived` | Returns the discovery status (`status`, `last_run_at`, `last_error`) and every derived domain (`id`, `value`, `excluded`, `discovered_at`). |
| `DELETE` | `/policies/{policyID}/rules/{ruleID}/derived/{derivedID}` | Excludes the domain: it leaves the next package, and refreshes do not re-add it. Returns `204`. |
| `POST` | `/policies/{policyID}/rules/{ruleID}/discover` | Queues a discovery run. Returns `202`. |

An exclusion is policy-wide: a value excluded under any rule of a policy leaves
that policy's package, even if another rule of the same policy also derived it.

These routes return `404` on a policy/rule/derived ownership mismatch, the
same way `getRuleFromPolicy` does today. They return `409` when the rule is not
a DOMAIN rule of a WHITELIST policy. Schemas go in `internal/common/schemas/`.
The `DerivedRuleServiceInterface` is declared in `api/handler/`. Swag
annotations stay short. Run `make openapi` afterwards.

### Configuration

New environment variables in `internal/orchestrator/config`:

| Variable | Default | Meaning |
| -------- | ------- | ------- |
| `AEGIS_DISCOVERY_ENABLED` | `true` | Master switch. When false, no worker or ticker starts and `POST …/discover` returns `503`. `GET …/derived` and `DELETE …/derived/{id}` keep working, so admins can still see and prune stored domains, which are still shipped. |
| `AEGIS_DISCOVERY_REFRESH` | `24h` | Age after which a SUCCEEDED discovery is re-run. |
| `AEGIS_DISCOVERY_TICK` | `15m` | How often the scheduler looks for stale discoveries. |
| `AEGIS_DISCOVERY_RETRY` | `1h` | Minimum wait before a FAILED discovery is retried. |
| `AEGIS_DISCOVERY_CHROME_PATH` | (auto) | Chromium binary path. |

The builder may add the bounds (link limit, timeouts, concurrency) as
variables too.

If Chromium cannot be found at startup, log one warning and run as if
discovery were disabled. The Orchestrator must still serve.

### Packaging

`packaging/orchestrator/Dockerfile` installs `chromium` (plus fonts if needed)
in the runtime stage. Chromium runs headless as the non-root `aegis` user.
Whether that needs `--no-sandbox` in the container is the builder's call; the
spec needs a comment justifying the choice.

## Testing Strategy

- **Store** (`arrangeStoreTest`): `ReplaceForRule` insert, prune, keep-excluded,
  and version-bump-only-on-change. Cascade on rule delete. Stale-discovery
  query, which must exclude BLACKLIST and IP rules.
- **Service:** a fake `Discoverer`. Cover normalization (ports, IPs, covered
  hosts, invalid names), success, failure that keeps the old set, notify-only-
  on-change, and scheduling from `RuleService` only for DOMAIN+WHITELIST.
  Snapshot merge in `propagation_service_test.go`: derived names are included
  for WHITELIST, excluded ones are left out, BLACKLIST is untouched, and an
  empty teacher set still revokes.
- **Handler:** a mock service, asserting status codes only (200, 204, 202,
  404, 409, 503).
- **Discoverer:** an integration test against two `httptest` servers, where
  page A loads CSS and a JS-injected script from host B. Because `httptest`
  binds to loopback, the private-address guard needs a test seam (an
  injectable address checker). Add a dedicated test that the guard aborts
  loopback requests when it is active. Skip it when Chromium
  is absent (`-short` / lookup failure), so `make tests` stays green without a
  browser.
- **e2e** (`make e2e`): a WHITELIST policy for a test site whose stylesheet is
  on a second test host. The test containers sit on private Docker addresses,
  so the private-address guard would block them. The e2e Orchestrator needs a
  test-only override (an undocumented `AEGIS_DISCOVERY_ALLOW_PRIVATE`, absent
  from the Dockerfile defaults and the docs) or public-looking test fixtures.
  This is the builder's call. Assert that the Sentinel's applied package contains
  the second host. Where the KVM headless-browser suite (#26) runs, assert that
  the stylesheet loads.
- Add new tested packages (e.g. `internal/orchestrator/infra/discovery`) to
  `TEST_PACKAGES`.

## Decisions Log

These are the user's decisions:

- Pre-discovery on the Orchestrator, instead of a time-window heuristic on the
  Sentinel. The heuristic depends on latency, cannot attribute queries, and
  leaks access.
- A headless browser (chromedp), not static HTML/CSS parsing.
- Front page plus a bounded set of same-site links, depth 1.
- Auto-apply, with admin pruning.
- Discovery never contacts private, loopback, or link-local addresses.

These are the designer's calls, open to change in review:

- Derived rules live in their own table, linked to the parent rule with
  cascade delete.
- Exact hostnames are stored, not eTLD+1.
- Triggers: rule write, a 24h periodic refresh, and an on-demand endpoint.
- Exclusion is a soft flag, so refreshes respect it.
- On failure, the previous derived set is kept.
- Derived rules are merged at snapshot build time, so the Sentinel does not
  change.
- When Chromium is missing, discovery is disabled with a warning, and startup
  does not fail.
- A rule value change wipes its derived rows and exclusions in the same
  transaction.
- Cross-rule coverage is filtered at snapshot time, not at discovery time.
- Disabling discovery stops runs only. Stored derived rows are still shipped,
  and GET/DELETE keep working.
- The scheduler ticks every 15m. Retry backoff for FAILED is 1h. A PENDING
  row older than twice the per-rule timeout is treated as stale.

## Left to the Builder

- Exact chromedp setup: per-run versus pooled browser, flags, sandboxing in the
  container.
- Default bounds: link limit (about 10), per-page and per-rule timeouts, idle
  window, worker concurrency.
- Which same-site links to pick when a page has more than the limit (document
  order is fine).
- Package placement of the scheduler (inside `DiscoveryService` or a small
  helper) and its wiring in `cmd/orchestrator` / `api/router.go`.
- Whether the discovery status is also exposed in the existing rule output
  schema.
- e2e topology for the two test sites.
