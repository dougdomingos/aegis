# Whitelist Resource Discovery Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** For every DOMAIN rule of a WHITELIST policy, the Orchestrator discovers the third-party hostnames the site loads, using headless Chromium. Those hostnames ship to Sentinels as extra DOMAIN rules, so whitelisted sites render fully.

**Architecture:** There is a new `derived_rules` + `rule_discoveries` persistence slice. A `Discoverer` interface (service layer) has a chromedp implementation in `infra/discovery`. A `DiscoveryService` owns a worker queue and a stale-refresh ticker, and `RuleService` schedules runs on rule writes. `PropagationService.buildMessage` merges active derived rules into WHITELIST snapshots, so the Sentinel and the wire format stay unchanged. A `DerivedRuleService` and `DerivedRuleHandler` expose list, exclude and trigger.

**Tech Stack:** Go 1.26.5, chi, SQLite (`modernc.org/sqlite`), `github.com/chromedp/chromedp` (new dependency, approved in brainstorming), Testcontainers for e2e.

**Spec:** `docs/superpowers/specs/2026-11-12-whitelist-resource-discovery-design.md`

## Global Constraints

- Module `dougdomingos.com/aegis`, Go `1.26.5`. Follow AGENTS.md layering: Store → Service → Handler, interfaces owned by consumers, `Entity*` naming.
- Every new symbol carries a doc comment starting with its name. Interface method implementations get no doc comment (AGENTS.md §4.2).
- Existing migrations must not change. New files: `009_create_derived_rule_table.sql`, `010_create_rule_discovery_table.sql`, one change each.
- Tests:
  - Use external packages (`store_test`, `service_test`, `handler_test`, `discovery_test`).
  - Names follow `Test<Type>_<Method>_<Scenario>_<ExpectedResult>`.
  - Follow Arrange-Act-Assert, with plain `t.Errorf` / `t.Fatalf`.
  - Use table-driven `map[string]struct{}` for multiple validations of one scenario.
  - Put helpers at the end of the file.
  - Write a skeleton first (arrange helpers + empty test signatures), then implement.
- Handler tests assert the HTTP status code only.
- Swag annotations stay short: `@Summary`, `@Tags`, `@ID`, `@Param`, `@Success`, `@Failure`, `@Router`. No descriptions.
- **No commits.** Every task ends by leaving changes in the working tree for developer review (AGENTS.md §6.1, user instructions). Never use `--no-verify`.
- Derived values must pass `rules.Validate` as DOMAIN. The Sentinel nacks the whole package otherwise.
- A derived-set change bumps the owning policy's version in the same transaction (`UPDATE policies SET version = version + 1, updated_at = CURRENT_TIMESTAMP …`).
- `rule_discoveries.last_run_at` is always written and compared through bound `time.Time` parameters in UTC, never `CURRENT_TIMESTAMP`, so the string comparisons in SQLite stay consistent.
- Defaults:
  - `AEGIS_DISCOVERY_ENABLED=true`
  - `AEGIS_DISCOVERY_REFRESH=24h`
  - `AEGIS_DISCOVERY_TICK=15m`
  - `AEGIS_DISCOVERY_RETRY=1h`
  - `AEGIS_DISCOVERY_CHROME_PATH` empty, meaning auto-detect
  - `AEGIS_DISCOVERY_ALLOW_PRIVATE=false`: test-only, undocumented, absent from the Dockerfile
- Fixed bounds, as constants in `infra/discovery` and `service`:
  - link limit `10`
  - per-page timeout `15s`
  - idle window `2s`
  - per-rule timeout `90s`
  - worker count `1`
  - queue capacity `256`

## Review Focus

1. **Chromium reports hosts as `CDN.Example.com.`, `cdn.example.com:8443`, `bad_host.example.com`, or an IP.** Expect them normalized: lowercase, no port or trailing dot, and invalid names and IPs dropped. Nothing invalid may reach the package. Pinned in Task 5, `TestDiscoveryService_RunDiscovery_WithRawHosts_StoresNormalizedValues`.
2. **A rule is deleted while its discovery runs.** Expect no panic and no notify. The run ends quietly, because `ReplaceForRule` fails on the FK or finds no rule. Pinned in Task 5, `TestDiscoveryService_RunDiscovery_WhenRuleDeletedMidRun_DoesNotNotify`.
3. **An admin creates or updates the same rule repeatedly, or the queue is full.** Expect `ScheduleDiscovery` to never block the HTTP request, and duplicates of a queued or running rule to be dropped. Pinned in Task 5, `TestDiscoveryService_ScheduleDiscovery_WithDuplicateRule_RunsOnce`.
4. **The site redirects off-domain (`example.com` → `www.example.org`).** Expect the redirect target to be kept as a derived host, since the parent does not cover it. Pinned in Task 5, inside the normalization table (`"off-site redirect kept"` case).
5. **The Orchestrator starts with discovery enabled but no Chromium installed.** Expect startup to succeed, one warning to be logged, `POST …/discover` to return 503, and GET and DELETE to still work. Pinned in Task 9, `TestNewRuntime_WithDiscoveryEnabledAndNoChrome_StartsWithoutDiscovery`.

---

### Task 1: Derived rule persistence (migrations, domain, store)

**Files:**
- Create: `internal/orchestrator/infra/migrations/sql/009_create_derived_rule_table.sql`
- Create: `internal/orchestrator/infra/migrations/sql/010_create_rule_discovery_table.sql`
- Create: `internal/orchestrator/domain/derived_rule.go`
- Create: `internal/orchestrator/store/derived_rule_store.go`
- Test: `internal/orchestrator/store/derived_rule_store_test.go`

**Interfaces:**
- Produces (`domain`):
  ```go
  type DiscoveryStatus string
  const (
      DiscoveryPending   DiscoveryStatus = "PENDING"
      DiscoverySucceeded DiscoveryStatus = "SUCCEEDED"
      DiscoveryFailed    DiscoveryStatus = "FAILED"
  )
  type DerivedRule struct { ID, RuleID int64; Value string; Excluded bool; DiscoveredAt time.Time }
  type RuleDiscovery struct { RuleID int64; Status DiscoveryStatus; LastRunAt *time.Time; LastError *string }
  type StaleDiscoveryCriteria struct { SucceededBefore, FailedBefore, PendingBefore time.Time }
  type DerivedRuleStore interface {
      ReplaceForRule(ctx context.Context, ruleID int64, values []string) (bool, error)
      ListByRule(ctx context.Context, ruleID int64) ([]DerivedRule, error)
      ListActiveByPolicy(ctx context.Context, policyID int64) ([]DerivedRule, error)
      GetByID(ctx context.Context, id int64) (*DerivedRule, error)
      Exclude(ctx context.Context, id int64) error
      GetDiscovery(ctx context.Context, ruleID int64) (*RuleDiscovery, error)
      SaveDiscovery(ctx context.Context, discovery RuleDiscovery) error
      ListStaleDiscoveries(ctx context.Context, criteria StaleDiscoveryCriteria) ([]int64, error)
  }
  ```
- Produces (`store`): `func NewDerivedRuleStore(db *sql.DB) *DerivedRuleStore`.

- [ ] **Step 1: Write the migrations.**
  - `009` contains exactly the `derived_rules` DDL from the spec: `UNIQUE (rule_id, value)` and `ON DELETE CASCADE` to `rules(id)`.
  - `010` contains the `rule_discoveries` DDL: `rule_id` is the PK and FK to `rules(id)` with `ON DELETE CASCADE`.
  - Run `go test ./internal/orchestrator/infra/migrations/...`. Expected: PASS.

- [ ] **Step 2: Write `domain/derived_rule.go`** with the types above. Document the semantics of each `DerivedRuleStore` method in the interface doc comments:
  - `ReplaceForRule`:
    - inserts missing values;
    - deletes non-excluded rows absent from `values`;
    - never touches excluded rows;
    - returns `changed=true` iff a non-excluded row was inserted or deleted;
    - bumps the policy version only when changed;
    - all in one transaction.
  - `ListActiveByPolicy`: non-excluded rows of every rule of the policy, ordered by `value`.
  - `Exclude`: sets `excluded=1` and bumps the version, only if not already excluded. Returns an error when the id is missing.
  - `SaveDiscovery`: upsert (`INSERT … ON CONFLICT(rule_id) DO UPDATE`).
  - `GetDiscovery` / `GetByID`: return `nil, nil` when absent, matching `RuleStore.GetByID`.
  - `ListStaleDiscoveries`: IDs of DOMAIN rules of WHITELIST policies where one of these holds:
    - there is no discovery row;
    - `SUCCEEDED` and `last_run_at < SucceededBefore`;
    - `FAILED` and `last_run_at < FailedBefore`;
    - `PENDING` and (`last_run_at IS NULL` or `< PendingBefore`).

- [ ] **Step 3: Write the store test skeleton.**
  - Add `arrangeDerivedRuleStoreTest(t)` at the end of the file. It uses `arrangeStoreDB` and returns the ctx, a `*store.DerivedRuleStore`, a `*store.RuleStore`, a `*store.PolicyStore`, and a seeded WHITELIST policy with one DOMAIN rule `site.test`.
  - Add seed helpers.
  - Add these empty tests:
    - `TestDerivedRuleStore_ReplaceForRule_WithNewValues_InsertsAndReportsChanged`
    - `TestDerivedRuleStore_ReplaceForRule_WithSameValues_ReportsUnchangedAndKeepsVersion`
    - `TestDerivedRuleStore_ReplaceForRule_WithMissingValue_DeletesIt`
    - `TestDerivedRuleStore_ReplaceForRule_WithExcludedValue_KeepsItExcluded`
    - `TestDerivedRuleStore_ReplaceForRule_WithChange_BumpsPolicyVersion`
    - `TestDerivedRuleStore_ReplaceForRule_WithInexistentRule_ReturnsError`
    - `TestDerivedRuleStore_ListActiveByPolicy_WithExcludedRow_OmitsIt`
    - `TestDerivedRuleStore_Exclude_WithActiveRow_ExcludesAndBumpsVersion`
    - `TestDerivedRuleStore_Exclude_WithInexistentID_ReturnsError`
    - `TestDerivedRuleStore_SaveDiscovery_Twice_Upserts`
    - `TestDerivedRuleStore_GetDiscovery_WithoutRow_ReturnsNil`
    - `TestDerivedRuleStore_ListStaleDiscoveries_WithEachState_ReturnsOnlyStale` (table: no row, fresh SUCCEEDED, old SUCCEEDED, fresh FAILED, old FAILED, fresh PENDING, old PENDING, BLACKLIST rule, IP rule)
    - `TestRuleStore_Remove_WithDerivedRows_CascadesDelete`

- [ ] **Step 4: Implement the tests.**
  - Example assertion for the excluded case:
    1. Seed values `a.cdn.test` and `b.cdn.test`.
    2. Exclude `b.cdn.test`.
    3. `ReplaceForRule(ruleID, ["a.cdn.test","b.cdn.test"])`.
    4. Expect `changed == false`, and `ListByRule` still returns `b.cdn.test` with `Excluded == true`.
  - For the stale table, compute the times as `now := time.Now().UTC()`:
    - `SucceededBefore = now.Add(-24h)`
    - `FailedBefore = now.Add(-1h)`
    - `PendingBefore = now.Add(-3m)`
    - Seed `last_run_at` values on each side of these bounds.
  - Run `go test ./internal/orchestrator/store/ -run 'DerivedRuleStore|CascadesDelete'`. Expected: FAIL (`undefined: store.NewDerivedRuleStore`).

- [ ] **Step 5: Implement `store/derived_rule_store.go`.**
  - Use `query.NewQueryExecutor` and `WithTx`, following `rule_store.go`.
  - Bump the version with `UPDATE policies SET version = version + 1, updated_at = CURRENT_TIMESTAMP WHERE id = (SELECT policy_id FROM rules WHERE id = ?)`.
  - `ReplaceForRule` on an inexistent rule must return an error, so the FK insert fails. Check rule existence first, and return an error when there is no rule even if `values` is empty.

- [ ] **Step 6: Verify.**
  - Run `go test ./internal/orchestrator/store/...`. Expected: PASS.
  - Leave changes uncommitted.

---

### Task 2: Rule value change wipes derived state

**Files:**
- Modify: `internal/orchestrator/store/rule_store.go` (`Update`)
- Test: `internal/orchestrator/store/rule_store_test.go`

**Interfaces:**
- Consumes: the tables from Task 1.
- Produces: no new symbols. `RuleStore.Update` now deletes the rule's `derived_rules` and `rule_discoveries` rows when `value` changes, inside its existing transaction.
  - Deleting the discovery row stands in for the spec's "reset to PENDING". A missing row is listed as stale and is rescheduled by `RuleService` (Task 7).

- [ ] **Step 1: Write the failing tests.**
  - `TestRuleStore_Update_WithChangedValue_RemovesDerivedRowsAndDiscovery`:
    1. Seed DOMAIN rule `site.test` with derived `cdn.test` (excluded) and `x.test`, plus a SUCCEEDED discovery.
    2. Update the value to `other.test`.
    3. Expect `ListByRule` to be empty and `GetDiscovery` to be nil.
  - `TestRuleStore_Update_WithSameValue_KeepsDerivedRows`: update only the protocol/port of an IP rule, or update with the same value. Expect the rows untouched.
  - Run `go test ./internal/orchestrator/store/ -run TestRuleStore_Update`. Expected: FAIL on the first test.

- [ ] **Step 2: Implement.**
  - Before `queryUpdateRuleByID`, execute inside `tx`:
    ```sql
    DELETE FROM derived_rules WHERE rule_id = ? AND (SELECT value FROM rules WHERE id = ?) <> ?
    DELETE FROM rule_discoveries WHERE rule_id = ? AND (SELECT value FROM rules WHERE id = ?) <> ?
    ```
  - Pass the args `(rule.ID, rule.ID, rule.Value)`.
  - Do not change any existing comment.

- [ ] **Step 3: Verify.**
  - Run `go test ./internal/orchestrator/store/...`. Expected: PASS.

---

### Task 3: Shared domain-coverage helper

**Files:**
- Modify: `internal/common/rules/rules.go`
- Test: `internal/common/rules/rules_test.go` (create it if absent; it uses the existing test package name of that directory)

**Interfaces:**
- Produces: `func CoversDomain(ruleDomain, host string) bool`. It reports whether `host` equals `ruleDomain` or is a subdomain of it, case-insensitive, on label boundaries. This is the same semantics as the Sentinel plugin's suffix match. Do not refactor `dnsserver/plugin.go`, which is out of scope.

- [ ] **Step 1: Write the failing table test** `TestRules_CoversDomain_WithCases_ReturnsExpected`:
  - `site.test` / `site.test` → true
  - `site.test` / `a.b.site.test` → true
  - `site.test` / `SITE.test` → true
  - `site.test` / `evilsite.test` → false
  - `site.test` / `test` → false
  - `site.test` / `site.test.evil` → false
  - Run `go test ./internal/common/rules/ -run CoversDomain`. Expected: FAIL (undefined).

- [ ] **Step 2: Implement it.** Lowercase both, then check `host == d || strings.HasSuffix(host, "."+d)`.

- [ ] **Step 3: Verify.**
  - Run `go test ./internal/common/rules/...`. Expected: PASS.

---

### Task 4: Chromium discoverer (infra)

**Files:**
- Modify: `go.mod`, `go.sum` (`go get github.com/chromedp/chromedp@latest`, then `go mod tidy`)
- Create: `internal/orchestrator/infra/discovery/discovery.go` (options, `ChromeDiscoverer`, `FindChrome`)
- Create: `internal/orchestrator/infra/discovery/guard.go` (`PublicAddress`, request guard)
- Create: `internal/orchestrator/infra/discovery/links.go` (`SameSiteLinks`)
- Test: `internal/orchestrator/infra/discovery/guard_test.go`, `links_test.go`, `discovery_test.go`
- Modify: `Makefile` (append `./internal/orchestrator/infra/discovery` to `TEST_PACKAGES`)

**Interfaces:**
- Produces:
  ```go
  const (
      DefaultLinkLimit   = 10
      DefaultPageTimeout = 15 * time.Second
      DefaultIdleWindow  = 2 * time.Second
  )
  type Options struct {
      ChromePath  string
      LinkLimit   int                       // 0 → DefaultLinkLimit
      PageTimeout time.Duration             // 0 → DefaultPageTimeout
      IdleWindow  time.Duration             // 0 → DefaultIdleWindow
      AllowAddr   func(netip.Addr) bool     // nil → PublicAddress
      Resolver    func(ctx context.Context, host string) ([]netip.Addr, error) // nil → net.DefaultResolver.LookupNetIP(ctx, "ip", host)
      URLsFor     func(domain string) []string // nil → ["https://<domain>/", "http://<domain>/"]
  }
  func NewChromeDiscoverer(opts Options) *ChromeDiscoverer
  func (d *ChromeDiscoverer) Discover(ctx context.Context, domain string) ([]string, error)
  func FindChrome(path string) (string, error)   // path if set and executable; else LookPath over "chromium", "chromium-browser", "google-chrome", "google-chrome-stable"
  func PublicAddress(addr netip.Addr) bool       // false for private (RFC1918 + IPv6 ULA), loopback, link-local (uni/multicast), unspecified; IPv4-mapped unmapped first
  func SameSiteLinks(domain string, base *url.URL, hrefs []string, limit int) []string
  ```
  - `Discover` returns the raw request hosts (`URL.Hostname()`, deduplicated). It does no normalization, which belongs to the service.
  - It returns an error when the first URL that loads is unavailable, or when the rule's own host is refused by the guard. The error message must say `private address` for the guard case.

- [ ] **Step 1: Write the failing pure tests.**
  - `TestDiscovery_PublicAddress_WithCases_ReturnsExpected`: a table that includes `10.1.2.3`, `172.16.0.1`, `192.168.1.1`, `127.0.0.1`, `169.254.1.1`, `::1`, `fe80::1`, `fd00::1`, `0.0.0.0`, `::ffff:10.0.0.1` → false, and `1.1.1.1`, `2606:4700::1111` → true.
  - `TestDiscovery_SameSiteLinks_WithMixedHrefs_ReturnsSameSiteUpToLimit`:
    - base `https://site.test/`, hrefs `/a`, `https://www.site.test/b`, `https://other.test/c`, `mailto:x`, `#top`, `/a` (duplicate), `javascript:void(0)`;
    - with limit 2, expect `["https://site.test/a","https://www.site.test/b"]`, in document order, without fragments.
  - Run `go test ./internal/orchestrator/infra/discovery/`. Expected: FAIL (undefined).

- [ ] **Step 2: Implement `guard.go` and `links.go`.** `SameSiteLinks` uses `rules.CoversDomain` (Task 3) on `url.Hostname()`.

- [ ] **Step 3: Write the Chromium integration test** `TestChromeDiscoverer_Discover_WithPageLoadingThirdPartyAssets_ReportsHosts`:
  1. Skip it when `FindChrome("")` errors (`t.Skip("chromium not installed")`).
  2. Start server B, which serves `/style.css` and `/late.js`.
  3. Start server A, serving `/`. The page:
     - links a stylesheet at `http://localhost:<portB>/style.css`;
     - has an inline script that, after `setTimeout(…, 200)`, appends `<script src="http://localhost:<portB>/late.js">`;
     - links to `/inner`.
  4. Server A serves `/inner`, which loads `http://localhost:<portB>/inner.png`.
  5. Create the discoverer with `AllowAddr: func(netip.Addr) bool { return true }`.
  6. Use `URLsFor` returning `["http://127.0.0.1:<portA>/"]`.
  7. Expect the result to contain `localhost` and `127.0.0.1`.
  8. Expect server B to have received `/late.js` and `/inner.png`, tracked with an atomic counter or a set guarded by a mutex.

  Then write `TestChromeDiscoverer_Discover_WithDefaultGuard_RefusesLoopback` with the same server A and the default `AllowAddr`. Expect an error containing `private address` and no hit on server A.

- [ ] **Step 4: Implement `ChromeDiscoverer.Discover`.**
  - Use `chromedp.NewExecAllocator`, with `chromedp.ExecPath(path)`, `chromedp.Headless` and `chromedp.DisableGPU`.
  - Add `chromedp.NoSandbox` only if the container needs it, with a comment justifying it.
  - Make a new browser context per `Discover` call and cancel it on return, so Chromium never outlives the call.
  - Enable `fetch.Enable()` with the default pattern.
  - Handle `fetch.EventRequestPaused` in a goroutine, because handlers must not block the listener:
    - resolve the host, or use the IP when the host is a literal;
    - if `AllowAddr` rejects any address, call `fetch.FailRequest(id, network.ErrorReasonBlockedByClient)`;
    - otherwise record the host and call `fetch.ContinueRequest(id)`.
  - Front page: navigate with a `PageTimeout` context, then sleep `IdleWindow`.
  - Collect `document.querySelectorAll('a[href]')` hrefs via `chromedp.Evaluate`.
  - Visit up to `LinkLimit` pages from `SameSiteLinks`, with the same timeout and idle window. Failures on inner pages are ignored.
  - Accepted race: DNS rebinding between the check and Chromium's own resolution. Note it in a comment.

- [ ] **Step 5: Verify.**
  - Run `go test ./internal/orchestrator/infra/discovery/... -v`. Expected: PASS. The Chromium tests may SKIP where Chromium is absent; report which.
  - Run `go build ./...`. Expected: success.

---

### Task 5: DiscoveryService (run, normalize, queue, refresh)

**Files:**
- Create: `internal/orchestrator/service/discovery_service.go`
- Create: `internal/orchestrator/service/mock_derived_rule_store_test.go`
- Create: `internal/orchestrator/service/mock_discoverer_test.go`
- Test: `internal/orchestrator/service/discovery_service_test.go`

**Interfaces:**
- Consumes:
  - `domain.DerivedRuleStore` (Task 1)
  - `rules.CoversDomain` and `rules.Validate` (Task 3)
  - `domain.RuleStore`, `domain.PolicyStore`, `PropagationNotifier` (existing)
- Produces:
  ```go
  // Discoverer loads a site and reports the hostnames its pages contact.
  type Discoverer interface { Discover(ctx context.Context, domain string) ([]string, error) }
  // DiscoveryScheduler queues a discovery run for a rule without blocking.
  type DiscoveryScheduler interface { ScheduleDiscovery(ctx context.Context, ruleID int64) }
  type DiscoveryConfig struct { Refresh, Tick, Retry, RuleTimeout time.Duration; Workers, QueueSize int }
  func NewDiscoveryService(derived domain.DerivedRuleStore, rules domain.RuleStore, policies domain.PolicyStore,
      discoverer Discoverer, notifier PropagationNotifier, cfg DiscoveryConfig, logger *slog.Logger, now func() time.Time) *DiscoveryService
  func (s *DiscoveryService) Start(ctx context.Context)              // starts cfg.Workers workers + ticker; first tick immediately; all stop on ctx.Done
  func (s *DiscoveryService) ScheduleDiscovery(ctx context.Context, ruleID int64) // non-blocking; drops if queued/running or queue full
  func (s *DiscoveryService) RunDiscovery(ctx context.Context, ruleID int64) error // one synchronous run
  func (s *DiscoveryService) EnqueueStale(ctx context.Context) error // one tick's work
  ```
  - Zero values fall back to defaults: `RuleTimeout` 90s, `Workers` 1, `QueueSize` 256.
  - A nil `notifier` disables notifications.

- [ ] **Step 1: Write the mocks.**
  - `MockDerivedRuleStore`: in-memory, following `MockRuleStore`'s style, with a `StoreErr` field. `ReplaceForRule` computes `changed` the same way as the real store, and errors when the rule ID is in a `MissingRules` set.
  - `MockDiscoverer`:
    - a `DiscoverFn func(ctx, domain) ([]string, error)` field;
    - a mutex-guarded `Calls []string`;
    - an optional `Block chan struct{}` for concurrency tests.

- [ ] **Step 2: Write the test skeleton.**
  - Add `arrangeDiscoveryServiceTest(t)` at the end. It returns the ctx, `*service.DiscoveryService`, the mocks, `*MockPropagationNotifier`, and a seeded WHITELIST policy with DOMAIN rule `site.test`.
  - Add these empty tests:
    - `TestDiscoveryService_RunDiscovery_WithRawHosts_StoresNormalizedValues`
    - `TestDiscoveryService_RunDiscovery_WithChangedSet_NotifiesPolicy`
    - `TestDiscoveryService_RunDiscovery_WithUnchangedSet_DoesNotNotify`
    - `TestDiscoveryService_RunDiscovery_WithDiscovererError_SavesFailedAndKeepsSet`
    - `TestDiscoveryService_RunDiscovery_WithSuccess_SavesSucceeded`
    - `TestDiscoveryService_RunDiscovery_WithBlacklistPolicy_Skips`
    - `TestDiscoveryService_RunDiscovery_WithIPRule_Skips`
    - `TestDiscoveryService_RunDiscovery_WhenRuleDeletedMidRun_DoesNotNotify`
    - `TestDiscoveryService_ScheduleDiscovery_WithDuplicateRule_RunsOnce`
    - `TestDiscoveryService_EnqueueStale_WithStaleRules_PassesCriteriaFromConfig`

- [ ] **Step 3: Implement the tests.** Key assertions:
  - Normalization table, with parent `site.test`. Raw hosts and expected stored values:
    - `"CDN.Example.com."` → `cdn.example.com`
    - `"cdn.example.com:8443"` → `cdn.example.com`
    - `"bad_host.example.com"` → dropped
    - `"10.0.0.1"` and `"2606:4700::1"` → dropped
    - `"localhost"` → dropped
    - `"www.site.test"` → dropped (covered by parent)
    - `"www.example.org"` → kept (`"off-site redirect kept"`)
    - duplicates → stored once
  - Failure test: seed derived `{cdn.example.com}`. The discoverer returns `errors.New("timeout")`. Expect the set unchanged, the discovery status `FAILED` with `LastError` containing `timeout`, and the error returned.
  - Status test: `LastRunAt` equals the injected `now()` (UTC).
  - Deleted mid-run: `DiscoverFn` adds the rule ID to `MissingRules` before returning. Expect `NotifyPolicy` never called and no panic. The returned error may be non-nil.
  - Duplicate scheduling:
    1. `Start(ctx)` with `Workers: 1`.
    2. The discoverer blocks on `Block`.
    3. Call `ScheduleDiscovery(ruleID)` three times.
    4. Close `Block`.
    5. Wait until the discovery status is `SUCCEEDED` (poll with a 2s deadline).
    6. Expect `len(Calls) == 1`.
  - Stale criteria: with `now = T`, `Refresh 24h`, `Retry 1h`, `RuleTimeout 90s`, the mock records `StaleDiscoveryCriteria{T-24h, T-1h, T-180s}`. Each returned ID is scheduled.
  - Run `go test ./internal/orchestrator/service/ -run DiscoveryService`. Expected: FAIL (undefined).

- [ ] **Step 4: Implement `discovery_service.go`.** `RunDiscovery` order:
  1. Load the rule. If it is nil or not DOMAIN, return nil.
  2. Load the policy. If it is nil or not WHITELIST, return nil.
  3. `SaveDiscovery{PENDING, LastRunAt: now()}`.
  4. `Discover` under `context.WithTimeout(ctx, RuleTimeout)`.
  5. On error, `SaveDiscovery{FAILED, now, err.Error()}` and return the error.
  6. Normalize: lowercase; `strings.TrimSuffix(h, ".")`; strip the port with `net.SplitHostPort` when it parses; drop it if `netip.ParseAddr` succeeds; drop `localhost`; drop it if `rules.Validate(DOMAIN, h)` fails; drop it if `rules.CoversDomain(rule.Value, h)`. Dedupe and sort.
  7. `ReplaceForRule`. On error, log and return it without notifying.
  8. `SaveDiscovery{SUCCEEDED, now}`.
  9. If changed, call `NotifyPolicy(policy.ID)`.

  The queue is a buffered channel of `int64` plus a mutex-guarded `map[int64]struct{}` of queued-or-running IDs. Remove an ID after its run.

- [ ] **Step 5: Verify.**
  - Run `go test -race ./internal/orchestrator/service/...`. Expected: PASS.

---

### Task 6: Merge derived rules into WHITELIST snapshots

**Files:**
- Modify: `internal/orchestrator/service/propagation_service.go` (struct field, setter, `buildMessage` ~line 496)
- Test: `internal/orchestrator/service/propagation_service_test.go`

**Interfaces:**
- Consumes: `domain.DerivedRuleStore.ListActiveByPolicy` (Task 1), `rules.CoversDomain` (Task 3).
- Produces: `func (service *PropagationService) SetDerivedRules(store domain.DerivedRuleStore)`. A nil store, the default, disables the merge, so existing callers and tests are unaffected.

- [ ] **Step 1: Write the failing tests.** Use the existing `propagationFixture`, a `MockDerivedRuleStore` (Task 5), and the existing delivery-capture path.
  - `TestPropagationService_BuildMessage_WithWhitelistAndDerivedRules_AppendsDomainRules`: teacher rule `site.test`, derived active `cdn.example.com`. Expect the delivered `Rules` to contain both, the second with `Type: "DOMAIN"`.
  - `TestPropagationService_BuildMessage_WithExcludedDerivedRule_OmitsIt`.
  - `TestPropagationService_BuildMessage_WithDerivedCoveredByTeacherRule_OmitsIt`: teacher rules `site.test` and `example.com`, derived `cdn.example.com` (from the site.test parent). Expect it absent.
  - `TestPropagationService_BuildMessage_WithDuplicateDerivedAcrossRules_SendsOnce`.
  - `TestPropagationService_BuildMessage_WithBlacklistPolicy_IgnoresDerived`.
  - `TestPropagationService_BuildMessage_WithNoTeacherRules_Revokes`: there are derived rows but no teacher rules. Expect `KindRevoke`.
  - Run `go test ./internal/orchestrator/service/ -run BuildMessage`. Expected: FAIL.

- [ ] **Step 2: Implement.**
  - The merge goes after the `len(policyRules) == 0` revoke check, only when `service.derived != nil && policy.Type == domain.WhitelistPolicyType`.
  - Skip values covered by any teacher DOMAIN rule, and dedupe.
  - A `ListActiveByPolicy` error fails the build, wrapped like the rules load error.

- [ ] **Step 3: Verify.**
  - Run `go test -race ./internal/orchestrator/service/...`. Expected: PASS.

---

### Task 7: RuleService schedules discovery

**Files:**
- Modify: `internal/orchestrator/service/rule_service.go`
- Test: `internal/orchestrator/service/rule_service_test.go`

**Interfaces:**
- Consumes: `DiscoveryScheduler` (Task 5).
- Produces: `func (service *RuleService) SetDiscoveryScheduler(scheduler DiscoveryScheduler)`. Nil, the default, disables scheduling. The constructor signature stays unchanged.

- [ ] **Step 1: Write the failing tests.** Add a tiny recording scheduler mock in the test file.
  - `TestRuleService_CreateRule_WithDomainRuleInWhitelist_SchedulesDiscovery`
  - `TestRuleService_CreateRule_WithIPRule_DoesNotSchedule`
  - `TestRuleService_CreateRule_WithBlacklistPolicy_DoesNotSchedule`
  - `TestRuleService_UpdateRule_WithChangedDomainValue_SchedulesDiscovery`
  - `TestRuleService_UpdateRule_WithUnchangedValue_DoesNotSchedule` (`IsEqual` short-circuit)
  - `TestRuleService_CreateRule_WithoutScheduler_Succeeds`
  - Run `go test ./internal/orchestrator/service/ -run TestRuleService`. Expected: FAIL.

- [ ] **Step 2: Implement.**
  - Add the private helper `scheduleDiscovery(ctx, rule *domain.Rule, previousValue string)`. It schedules when the scheduler is not nil, the rule is DOMAIN, the policy (via `policies.GetByID`) is WHITELIST, and the value differs from `previousValue`. On create, `previousValue` is `""`.
  - Call it after `notifyPolicy` in `CreateRule` and `UpdateRule`.
  - Scheduling is best effort: a policy lookup error skips scheduling silently, like `notifyPolicy`. The periodic refresh catches the rule later.

- [ ] **Step 3: Verify.**
  - Run `go test ./internal/orchestrator/service/...`. Expected: PASS.

---

### Task 8: Derived rule API (errors, schemas, service, handler)

**Files:**
- Create: `internal/common/errors/derived_rule.go`
- Create: `internal/common/schemas/derived_rule.go`
- Create: `internal/orchestrator/service/derived_rule_service.go`
- Test: `internal/orchestrator/service/derived_rule_service_test.go`
- Create: `internal/orchestrator/api/handler/derived_rule_handler.go`
- Create: `internal/orchestrator/api/handler/mock_derived_rule_service_test.go`
- Test: `internal/orchestrator/api/handler/derived_rule_handler_test.go`
- Regenerate: `collections/orchestrator/openapi.yml` via `make openapi`

**Interfaces:**
- Produces (`errors`):
  - `ErrDerivedRuleNotFound` ("requested derived rule not found")
  - `ErrDiscoveryNotApplicable` ("discovery only applies to DOMAIN rules of WHITELIST policies")
  - `ErrDiscoveryDisabled` ("resource discovery is disabled")
- Produces (`schemas`):
  ```go
  type ListDerivedRulesSchema struct { PolicyID int64 `json:"-"`; RuleID int `json:"-"` }
  type ExcludeDerivedRuleSchema struct { PolicyID int64 `json:"-"`; RuleID int `json:"-"`; ID int64 `json:"-"` }
  type TriggerDiscoverySchema struct { PolicyID int64 `json:"-"`; RuleID int `json:"-"` }
  type DerivedRuleOutputSchema struct { ID int64 `json:"id"`; Value string `json:"value"`; Excluded bool `json:"excluded"`; DiscoveredAt time.Time `json:"discovered_at"` }
  type DerivedRulesOutputSchema struct {
      RuleID int64 `json:"rule_id"`; Status domain.DiscoveryStatus `json:"status"`
      LastRunAt *time.Time `json:"last_run_at,omitempty"`; LastError *string `json:"last_error,omitempty"`
      Domains []DerivedRuleOutputSchema `json:"domains"`
  }
  ```
  - With no discovery row, `Status` is `PENDING`, and `Domains` is never nil.
- Produces (`service`):
  ```go
  func NewDerivedRuleService(derived domain.DerivedRuleStore, rules domain.RuleStore, policies domain.PolicyStore, scheduler DiscoveryScheduler) *DerivedRuleService
  func (s *DerivedRuleService) ListDerivedRules(ctx context.Context, p schemas.ListDerivedRulesSchema) (*schemas.DerivedRulesOutputSchema, error)
  func (s *DerivedRuleService) ExcludeDerivedRule(ctx context.Context, p schemas.ExcludeDerivedRuleSchema) error
  func (s *DerivedRuleService) TriggerDiscovery(ctx context.Context, p schemas.TriggerDiscoverySchema) error
  ```
  - A nil `scheduler` means disabled: `TriggerDiscovery` returns `ErrDiscoveryDisabled`.
  - Every method resolves ownership the way `getRuleFromPolicy` does: a missing policy gives `ErrPolicyNotFound`, and a missing or foreign rule gives `ErrRuleNotFound`.
  - A rule that is not DOMAIN, or a policy that is not WHITELIST, gives `ErrDiscoveryNotApplicable`.
  - In `ExcludeDerivedRule`, a derived row that is missing or belongs to another rule gives `ErrDerivedRuleNotFound`.
- Produces (`handler`): `DerivedRuleServiceInterface` (the three methods) and `NewDerivedRuleHandler(s DerivedRuleServiceInterface) *DerivedRuleHandler`. `RegisterRoutes` registers these full paths on the root router; chi resolves them alongside the `RuleHandler` mount, which was verified:
  - `GET /policies/{policyID}/rules/{ruleID}/derived` → 200
  - `DELETE /policies/{policyID}/rules/{ruleID}/derived/{derivedID}` → 204
  - `POST /policies/{policyID}/rules/{ruleID}/discover` → 202

- [ ] **Step 1: Write the service tests**, with skeleton first and `arrangeDerivedRuleServiceTest` plus `mapOutputToDerivedRules` at the end, per AGENTS.md §5.3.2:
  - `TestDerivedRuleService_ListDerivedRules_WithRows_ReturnsStatusAndDomains`
  - `TestDerivedRuleService_ListDerivedRules_WithoutDiscovery_ReturnsPendingAndEmptyDomains`
  - `TestDerivedRuleService_ListDerivedRules_WithForeignRule_ReturnsRuleNotFound`
  - `TestDerivedRuleService_ListDerivedRules_WithIPRule_ReturnsNotApplicable`
  - `TestDerivedRuleService_ExcludeDerivedRule_WithOwnedRow_Excludes`
  - `TestDerivedRuleService_ExcludeDerivedRule_WithRowOfOtherRule_ReturnsDerivedNotFound`
  - `TestDerivedRuleService_TriggerDiscovery_WithScheduler_Schedules`
  - `TestDerivedRuleService_TriggerDiscovery_WithoutScheduler_ReturnsDisabled`
  - Run them and expect FAIL. Implement. Run `go test ./internal/orchestrator/service/...` and expect PASS.

- [ ] **Step 2: Write the handler tests.** The mock overrides each method per scenario, and the tests assert the status code only:
  - `TestDerivedRuleHandler_List_WithResult_Returns200`
  - `…_List_WithRuleNotFound_Returns404`
  - `…_List_WithNotApplicable_Returns409`
  - `…_List_WithInvalidRuleID_Returns400`
  - `…_Exclude_WithSuccess_Returns204`
  - `…_Exclude_WithDerivedNotFound_Returns404`
  - `…_Trigger_WithSuccess_Returns202`
  - `…_Trigger_WithDisabled_Returns503`
  - `…_Trigger_WithNotApplicable_Returns409`
  - Run them and expect FAIL.

- [ ] **Step 3: Implement the handler.**
  - Reuse `parsePolicyID` for `policyID`, `ruleID` and `derivedID`.
  - Use `utils.MapByError` to map the policy, rule and derived-rule not-found errors to 404, `ErrDiscoveryNotApplicable` to 409, and `ErrDiscoveryDisabled` to 503.
  - Use `utils.EncodeToJSON` for 200. Write the 204 and 202 statuses with an empty body.
  - Add short swag annotations under `@Tags Rules`, with the IDs `listDerivedRules`, `excludeDerivedRule` and `triggerDiscovery`.

- [ ] **Step 4: Verify.**
  - Run `go test ./internal/orchestrator/api/handler/...`. Expected: PASS.
  - Run `make openapi`. Expected: the three new paths appear in `collections/orchestrator/openapi.yml`.

---

### Task 9: Configuration, wiring, packaging

**Files:**
- Modify: `internal/orchestrator/config/config.go` and `config_test.go`
- Modify: `internal/orchestrator/api/router.go` (`Runtime`, `NewRuntime`)
- Test: `internal/orchestrator/api/router_test.go` (or the existing test file of package `api`)
- Modify: `cmd/orchestrator/main.go`
- Modify: `packaging/orchestrator/Dockerfile`

**Interfaces:**
- Consumes: everything above.
- Produces:
  - `Config` fields: `DiscoveryEnabled bool`, `DiscoveryRefresh`, `DiscoveryTick`, `DiscoveryRetry time.Duration`, `DiscoveryChromePath string`, `DiscoveryAllowPrivate bool`.
  - `Runtime.Discovery *service.DiscoveryService` (nil when disabled).

- [ ] **Step 1: Write the config tests.**
  - `TestConfig_Load_WithoutDiscoveryEnv_UsesDefaults`: expects `true`, `24h`, `15m`, `1h`, `""` and `false`.
  - `TestConfig_Load_WithDiscoveryOverrides_ParsesThem`.
  - `TestConfig_Load_WithInvalidDiscoveryDurations_ReturnsError`: a table over `AEGIS_DISCOVERY_REFRESH`, `_TICK` and `_RETRY` with `soon` and `-1h`. The error mentions the variable name.
  - `TestConfig_Load_WithInvalidDiscoveryEnabled_ReturnsError`: `AEGIS_DISCOVERY_ENABLED=maybe`. Parse with `strconv.ParseBool`.
  - Implement with `parse*` helpers following `parseStalenessGrace`. Run `go test ./internal/orchestrator/config/...` and expect PASS.

- [ ] **Step 2: Write the wiring tests.**
  - `TestNewRuntime_WithDiscoveryEnabledAndNoChrome_StartsWithoutDiscovery`: `cfg.DiscoveryEnabled=true`, `DiscoveryChromePath="/nonexistent/chromium"`. Expect `err == nil` and `runtime.Discovery == nil`, and `POST /policies/{id}/rules/{id}/discover` on a seeded WHITELIST DOMAIN rule returns 503.
  - `TestNewRuntime_WithDiscoveryDisabled_ListDerivedReturns200`: same seed, GET derived returns 200.
  - Seed through the HTTP API on the returned router, with an in-memory DB via `infra.InitDB(":memory:")` or the package's existing helper.

- [ ] **Step 3: Implement the wiring in `NewRuntime`.**
  1. `derivedStore := store.NewDerivedRuleStore(db)`.
  2. `propagationService.SetDerivedRules(derivedStore)`.
  3. Build `ruleService`.
  4. If `cfg.DiscoveryEnabled`, call `discovery.FindChrome(cfg.DiscoveryChromePath)`.
     - On error, log one warning (`logger` may be nil, so guard it as `NewPropagationService` does) and leave discovery off.
     - On success, build `NewChromeDiscoverer(Options{ChromePath: path, AllowAddr: allowAll-if-cfg.DiscoveryAllowPrivate-else-nil})` and `NewDiscoveryService(…, DiscoveryConfig{Refresh, Tick, Retry from cfg})`, then call `ruleService.SetDiscoveryScheduler(ds)`.
  5. Pass the scheduler to `NewDerivedRuleService`.
     - **Pass an untyped `nil` when discovery is off.** Never pass a nil `*DiscoveryService` wrapped in the interface.
  6. Register `handler.NewDerivedRuleHandler(...)`.

- [ ] **Step 4: Update `main.go`.** After `runtime.Propagation.Start`, add `if runtime.Discovery != nil { runtime.Discovery.Start(propagationCtx) }`. Cancelling `propagationCtx` on shutdown stops it.

- [ ] **Step 5: Update the Dockerfile.**
  - In the runtime stage, add `apk add --no-cache chromium` (plus `font-noto` if pages fail to render without fonts) before the user setup.
  - Extend the defaults comment with the discovery variables, but not `AEGIS_DISCOVERY_ALLOW_PRIVATE`.
  - Run `docker build -f packaging/orchestrator/Dockerfile .` and expect success.
  - Then run the container with dummy key/secret and check its log shows no Chromium-missing warning.

- [ ] **Step 6: Verify.**
  - Run `make tests`. Expected: PASS.
  - Run `make coverage`. Expected: total ≥ 75%.

---

### Task 10: End-to-end coverage

**Files:**
- Modify: `e2e/containers/Dockerfile` (runtime: `apk add --no-cache chromium`)
- Modify: `e2e/containers/harness_test.go` (an orchestrator option to set extra env; site containers)
- Create: `e2e/containers/discovery_e2e_test.go`

**Interfaces:**
- Consumes: the public API from Task 8, plus the existing helpers `createPolicy`, `createRule`, `linkPolicy`, `waitForDig` and `doJSON`.

- [ ] **Step 1: Write `TestDiscoveryE2E_WithWhitelistedSite_AllowsThirdPartyAssetHost`.**
  1. Start two `nginx:alpine` containers on the fleet network, with aliases `site.test` and `cdn.test`. Use `injectedFile` to serve `site.test/index.html`, which links `http://cdn.test/style.css`.
  2. Start the orchestrator with `AEGIS_DISCOVERY_ALLOW_PRIVATE=true`.
  3. Create a WHITELIST policy with DOMAIN rule `site.test`, link it to one Sentinel, and wait for ACK.
  4. Poll `GET /policies/{id}/rules/{ruleID}/derived` until `status == SUCCEEDED` (60s deadline). Expect `domains` to contain `cdn.test`.
  5. On the Sentinel, expect `waitForDig("cdn.test", "status: NOERROR")`.
  6. `DELETE` the derived row, then expect `waitForDig("cdn.test", "status: REFUSED")`.

- [ ] **Step 2: Verify.**
  - Run `make e2e`. Expected: PASS, with the existing suites still passing.
  - If Docker is unavailable locally, report that plainly.
- [ ] **Step 3 (optional, where the KVM lab exists):** run `make vm-test` and report the outcome. No new VM test is required by this plan.

---

## Final verification (before handing back)

- `make tests` passes. `make coverage` reports a total ≥ 75%, reported verbatim.
- `go vet ./...` passes, and `golangci-lint run` is clean on the changed packages.
- `make openapi` leaves no diff after a second run.
- `git status` lists only the files named in this plan, plus `go.mod`/`go.sum`, the Makefile and `openapi.yml`. Nothing is committed.
