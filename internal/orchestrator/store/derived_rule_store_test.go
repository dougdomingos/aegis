package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"dougdomingos.com/aegis/internal/orchestrator/domain"
	"dougdomingos.com/aegis/internal/orchestrator/store"
)

// ============================================================================
// ReplaceForRule
// ============================================================================

func TestDerivedRuleStore_ReplaceForRule_WithNewValues_InsertsAndReportsChanged(t *testing.T) {
	ctx, stores := arrangeDerivedRuleStoreTest(t)

	changed, err := stores.derived.ReplaceForRule(ctx, stores.ruleID, "site.test", []string{"a.cdn.test", "b.cdn.test"})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if !changed {
		t.Errorf("expected changed to be true")
	}

	assertDerivedValues(t, listDerived(t, ctx, stores), "a.cdn.test", "b.cdn.test")
}

func TestDerivedRuleStore_ReplaceForRule_WithSameValues_ReportsUnchangedAndKeepsVersion(t *testing.T) {
	ctx, stores := arrangeDerivedRuleStoreTest(t)
	seedDerived(t, ctx, stores, "a.cdn.test", "b.cdn.test")
	before := backdatePolicy(t, ctx, stores.ruleStores)

	changed, err := stores.derived.ReplaceForRule(ctx, stores.ruleID, "site.test", []string{"b.cdn.test", "a.cdn.test"})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if changed {
		t.Errorf("expected changed to be false")
	}

	assertPolicyUnchanged(t, before, getPolicy(t, ctx, stores.ruleStores))
}

func TestDerivedRuleStore_ReplaceForRule_WithMissingValue_DeletesIt(t *testing.T) {
	ctx, stores := arrangeDerivedRuleStoreTest(t)
	seedDerived(t, ctx, stores, "a.cdn.test", "b.cdn.test")

	changed, err := stores.derived.ReplaceForRule(ctx, stores.ruleID, "site.test", []string{"a.cdn.test"})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if !changed {
		t.Errorf("expected changed to be true")
	}

	assertDerivedValues(t, listDerived(t, ctx, stores), "a.cdn.test")
}

func TestDerivedRuleStore_ReplaceForRule_WithExcludedValue_KeepsItExcluded(t *testing.T) {
	ctx, stores := arrangeDerivedRuleStoreTest(t)
	seedDerived(t, ctx, stores, "a.cdn.test", "b.cdn.test")
	excludeDerived(t, ctx, stores, "b.cdn.test")

	changed, err := stores.derived.ReplaceForRule(ctx, stores.ruleID, "site.test", []string{"a.cdn.test", "b.cdn.test"})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if changed {
		t.Errorf("expected changed to be false")
	}

	derived := listDerived(t, ctx, stores)
	assertDerivedValues(t, derived, "a.cdn.test", "b.cdn.test")

	for _, row := range derived {
		if row.Value == "b.cdn.test" && !row.Excluded {
			t.Errorf("expected b.cdn.test to remain excluded")
		}
	}
}

func TestDerivedRuleStore_ReplaceForRule_WithChange_BumpsPolicyVersion(t *testing.T) {
	ctx, stores := arrangeDerivedRuleStoreTest(t)
	before := backdatePolicy(t, ctx, stores.ruleStores)

	if _, err := stores.derived.ReplaceForRule(ctx, stores.ruleID, "site.test", []string{"a.cdn.test"}); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	assertPolicyBumped(t, before, getPolicy(t, ctx, stores.ruleStores))
}

func TestDerivedRuleStore_ReplaceForRule_WithChangedValue_ReturnsErrAndWritesNothing(t *testing.T) {
	ctx, stores := arrangeDerivedRuleStoreTest(t)
	seedDerived(t, ctx, stores, "a.cdn.test")
	before := backdatePolicy(t, ctx, stores.ruleStores)

	changed, err := stores.derived.ReplaceForRule(ctx, stores.ruleID, "old-site.test", []string{"old-cdn.test"})
	if !errors.Is(err, domain.ErrRuleValueChanged) {
		t.Fatalf("expected ErrRuleValueChanged, got %v", err)
	}

	if changed {
		t.Errorf("expected changed to be false")
	}

	assertDerivedValues(t, listDerived(t, ctx, stores), "a.cdn.test")
	assertPolicyUnchanged(t, before, getPolicy(t, ctx, stores.ruleStores))
}

func TestDerivedRuleStore_ReplaceForRule_WithInexistentRule_ReturnsError(t *testing.T) {
	ctx, stores := arrangeDerivedRuleStoreTest(t)

	for name, values := range map[string][]string{
		"with values":    {"a.cdn.test"},
		"without values": nil,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := stores.derived.ReplaceForRule(ctx, 9999, "site.test", values); err == nil {
				t.Errorf("expected error for inexistent rule, got nil")
			}
		})
	}
}

// ============================================================================
// ListActiveByPolicy
// ============================================================================

func TestDerivedRuleStore_ListActiveByPolicy_WithExcludedRow_OmitsIt(t *testing.T) {
	ctx, stores := arrangeDerivedRuleStoreTest(t)
	seedDerived(t, ctx, stores, "b.cdn.test", "a.cdn.test", "c.cdn.test")
	excludeDerived(t, ctx, stores, "c.cdn.test")

	active, err := stores.derived.ListActiveByPolicy(ctx, stores.policyID)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	assertDerivedValues(t, active, "a.cdn.test", "b.cdn.test")
}

func TestDerivedRuleStore_ListActiveByPolicy_WithValueExcludedUnderOtherRule_OmitsIt(t *testing.T) {
	ctx, stores := arrangeDerivedRuleStoreTest(t)
	seedDerived(t, ctx, stores, "a.cdn.test", "shared.cdn.test")
	other := seedRule(t, ctx, stores.rules, domain.Rule{PolicyID: stores.policyID, Type: domain.DomainRuleType, Value: "other.test"})
	seedRuleDerived(t, ctx, stores, other, "shared.cdn.test")
	excludeRuleDerived(t, ctx, stores, other.ID, "shared.cdn.test")

	active, err := stores.derived.ListActiveByPolicy(ctx, stores.policyID)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	assertDerivedValues(t, active, "a.cdn.test")
}

func TestDerivedRuleStore_ListActiveByPolicy_WithOtherPolicyRows_OmitsThem(t *testing.T) {
	ctx, stores := arrangeDerivedRuleStoreTest(t)
	seedDerived(t, ctx, stores, "a.cdn.test")

	otherPolicy, err := stores.policies.Create(ctx, "Other Policy", domain.WhitelistPolicyType)
	if err != nil {
		t.Fatalf("failed to seed policy: %v", err)
	}

	other := seedRule(t, ctx, stores.rules, domain.Rule{PolicyID: otherPolicy.ID, Type: domain.DomainRuleType, Value: "other.test"})
	seedRuleDerived(t, ctx, stores, other, "a.cdn.test", "other.cdn.test")
	excludeRuleDerived(t, ctx, stores, other.ID, "a.cdn.test")

	active, err := stores.derived.ListActiveByPolicy(ctx, stores.policyID)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	assertDerivedValues(t, active, "a.cdn.test")

	for _, row := range active {
		if row.RuleID != stores.ruleID {
			t.Errorf("expected only rows of rule %d, got a row of rule %d", stores.ruleID, row.RuleID)
		}
	}
}

// ============================================================================
// Exclude
// ============================================================================

func TestDerivedRuleStore_Exclude_WithActiveRow_ExcludesAndBumpsVersion(t *testing.T) {
	ctx, stores := arrangeDerivedRuleStoreTest(t)
	seedDerived(t, ctx, stores, "a.cdn.test")
	before := backdatePolicy(t, ctx, stores.ruleStores)
	id := listDerived(t, ctx, stores)[0].ID

	if err := stores.derived.Exclude(ctx, id); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	row, err := stores.derived.GetByID(ctx, id)
	if err != nil || row == nil {
		t.Fatalf("failed to fetch derived rule: %v", err)
	}

	if !row.Excluded {
		t.Errorf("expected derived rule to be excluded")
	}

	assertPolicyBumped(t, before, getPolicy(t, ctx, stores.ruleStores))
}

func TestDerivedRuleStore_Exclude_WithInexistentID_ReturnsError(t *testing.T) {
	ctx, stores := arrangeDerivedRuleStoreTest(t)

	if err := stores.derived.Exclude(ctx, 9999); err == nil {
		t.Errorf("expected error for inexistent id, got nil")
	}
}

// ============================================================================
// SaveDiscovery / GetDiscovery
// ============================================================================

func TestDerivedRuleStore_SaveDiscovery_Twice_Upserts(t *testing.T) {
	ctx, stores := arrangeDerivedRuleStoreTest(t)
	first := time.Now().UTC().Add(-time.Hour)
	second := time.Now().UTC()
	message := "boom"

	saveDiscovery(t, ctx, stores, domain.DiscoveryFailed, &first, &message)
	saveDiscovery(t, ctx, stores, domain.DiscoverySucceeded, &second, nil)

	got, err := stores.derived.GetDiscovery(ctx, stores.ruleID)
	if err != nil || got == nil {
		t.Fatalf("failed to fetch discovery: %v", err)
	}

	if got.Status != domain.DiscoverySucceeded {
		t.Errorf("expected status %s, got %s", domain.DiscoverySucceeded, got.Status)
	}

	if got.LastRunAt == nil || !got.LastRunAt.Equal(second) {
		t.Errorf("expected last_run_at %v, got %v", second, got.LastRunAt)
	}

	if got.LastError != nil {
		t.Errorf("expected nil last_error, got %q", *got.LastError)
	}
}

func TestDerivedRuleStore_GetDiscovery_WithoutRow_ReturnsNil(t *testing.T) {
	ctx, stores := arrangeDerivedRuleStoreTest(t)

	got, err := stores.derived.GetDiscovery(ctx, stores.ruleID)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if got != nil {
		t.Errorf("expected nil discovery, got %+v", got)
	}
}

// ============================================================================
// ListStaleDiscoveries
// ============================================================================

func TestDerivedRuleStore_ListStaleDiscoveries_WithEachState_ReturnsOnlyStale(t *testing.T) {
	now := time.Now().UTC()
	criteria := domain.StaleDiscoveryCriteria{
		SucceededBefore: now.Add(-24 * time.Hour),
		FailedBefore:    now.Add(-1 * time.Hour),
		PendingBefore:   now.Add(-3 * time.Minute),
	}

	tests := map[string]struct {
		policyType domain.PolicyType
		ruleType   domain.RuleType
		ruleValue  string
		status     domain.DiscoveryStatus // empty means no discovery row
		lastRunAt  *time.Time
		stale      bool
	}{
		"no row":            {domain.WhitelistPolicyType, domain.DomainRuleType, "x.test", "", nil, true},
		"fresh succeeded":   {domain.WhitelistPolicyType, domain.DomainRuleType, "x.test", domain.DiscoverySucceeded, timeAgo(now, 23*time.Hour), false},
		"old succeeded":     {domain.WhitelistPolicyType, domain.DomainRuleType, "x.test", domain.DiscoverySucceeded, timeAgo(now, 25*time.Hour), true},
		"fresh failed":      {domain.WhitelistPolicyType, domain.DomainRuleType, "x.test", domain.DiscoveryFailed, timeAgo(now, 30*time.Minute), false},
		"old failed":        {domain.WhitelistPolicyType, domain.DomainRuleType, "x.test", domain.DiscoveryFailed, timeAgo(now, 2*time.Hour), true},
		"fresh pending":     {domain.WhitelistPolicyType, domain.DomainRuleType, "x.test", domain.DiscoveryPending, timeAgo(now, time.Minute), false},
		"old pending":       {domain.WhitelistPolicyType, domain.DomainRuleType, "x.test", domain.DiscoveryPending, timeAgo(now, 10*time.Minute), true},
		"pending never run": {domain.WhitelistPolicyType, domain.DomainRuleType, "x.test", domain.DiscoveryPending, nil, true},
		"blacklist rule":    {domain.BlacklistPolicyType, domain.DomainRuleType, "x.test", "", nil, false},
		"ip rule":           {domain.WhitelistPolicyType, domain.IPRuleType, "10.0.0.1", "", nil, false},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctx, stores := arrangeDerivedRuleStoreTest(t)

			policy, err := stores.policies.Create(ctx, "Scenario Policy", tc.policyType)
			if err != nil {
				t.Fatalf("failed to seed policy: %v", err)
			}

			rule := seedRule(t, ctx, stores.rules, domain.Rule{PolicyID: policy.ID, Type: tc.ruleType, Value: tc.ruleValue})
			if tc.status != "" {
				err := stores.derived.SaveDiscovery(ctx, domain.RuleDiscovery{RuleID: rule.ID, Status: tc.status, LastRunAt: tc.lastRunAt})
				if err != nil {
					t.Fatalf("failed to seed discovery: %v", err)
				}
			}

			ids, err := stores.derived.ListStaleDiscoveries(ctx, criteria)
			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}

			found := false
			for _, id := range ids {
				if id == rule.ID {
					found = true
				}
			}

			if found != tc.stale {
				t.Errorf("expected stale=%v for rule %d, got ids %v", tc.stale, rule.ID, ids)
			}
		})
	}
}

// ============================================================================
// Cascade
// ============================================================================

func TestRuleStore_Remove_WithDerivedRows_CascadesDelete(t *testing.T) {
	ctx, stores := arrangeDerivedRuleStoreTest(t)
	seedDerived(t, ctx, stores, "a.cdn.test")
	saveDiscovery(t, ctx, stores, domain.DiscoverySucceeded, nil, nil)

	if err := stores.rules.Remove(ctx, stores.ruleID); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if rows := listDerived(t, ctx, stores); len(rows) != 0 {
		t.Errorf("expected derived rows to be deleted, got %d", len(rows))
	}

	discovery, err := stores.derived.GetDiscovery(ctx, stores.ruleID)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if discovery != nil {
		t.Errorf("expected discovery to be deleted, got %+v", discovery)
	}
}

// ============================================================================
// Helpers
// ============================================================================

// derivedStores bundles the stores and the seeded policy and rule required by
// derived rule test scenarios.
type derivedStores struct {
	*ruleStores
	derived *store.DerivedRuleStore
	ruleID  int64
}

// arrangeDerivedRuleStoreTest provisions the schema, builds the stores over the
// same database and seeds a WHITELIST policy with the DOMAIN rule site.test.
func arrangeDerivedRuleStoreTest(t *testing.T) (context.Context, *derivedStores) {
	t.Helper()

	ctx, base := arrangeRuleStoreTest(t)
	rule := seedRule(t, ctx, base.rules, domain.Rule{PolicyID: base.policyID, Type: domain.DomainRuleType, Value: "site.test"})

	return ctx, &derivedStores{
		ruleStores: base,
		derived:    store.NewDerivedRuleStore(base.db),
		ruleID:     rule.ID,
	}
}

// seedDerived replaces the derived rules of the seeded rule with values.
func seedDerived(t *testing.T, ctx context.Context, stores *derivedStores, values ...string) {
	t.Helper()

	if _, err := stores.derived.ReplaceForRule(ctx, stores.ruleID, "site.test", values); err != nil {
		t.Fatalf("failed to seed derived rules: %v", err)
	}
}

// excludeDerived excludes the derived rule of the seeded rule with value.
func excludeDerived(t *testing.T, ctx context.Context, stores *derivedStores, value string) {
	t.Helper()

	for _, row := range listDerived(t, ctx, stores) {
		if row.Value == value {
			if err := stores.derived.Exclude(ctx, row.ID); err != nil {
				t.Fatalf("failed to exclude derived rule: %v", err)
			}

			return
		}
	}

	t.Fatalf("derived rule %q not found", value)
}

// seedRuleDerived replaces the derived rules of rule with values.
func seedRuleDerived(t *testing.T, ctx context.Context, stores *derivedStores, rule domain.Rule, values ...string) {
	t.Helper()

	if _, err := stores.derived.ReplaceForRule(ctx, rule.ID, rule.Value, values); err != nil {
		t.Fatalf("failed to seed derived rules: %v", err)
	}
}

// excludeRuleDerived excludes the derived rule of ruleID with value.
func excludeRuleDerived(t *testing.T, ctx context.Context, stores *derivedStores, ruleID int64, value string) {
	t.Helper()

	rows, err := stores.derived.ListByRule(ctx, ruleID)
	if err != nil {
		t.Fatalf("failed to list derived rules: %v", err)
	}

	for _, row := range rows {
		if row.Value == value {
			if err := stores.derived.Exclude(ctx, row.ID); err != nil {
				t.Fatalf("failed to exclude derived rule: %v", err)
			}

			return
		}
	}

	t.Fatalf("derived rule %q of rule %d not found", value, ruleID)
}

// listDerived lists every derived rule of the seeded rule.
func listDerived(t *testing.T, ctx context.Context, stores *derivedStores) []domain.DerivedRule {
	t.Helper()

	rows, err := stores.derived.ListByRule(ctx, stores.ruleID)
	if err != nil {
		t.Fatalf("failed to list derived rules: %v", err)
	}

	return rows
}

// saveDiscovery persists a discovery state for the seeded rule.
func saveDiscovery(t *testing.T, ctx context.Context, stores *derivedStores, status domain.DiscoveryStatus, lastRunAt *time.Time, lastError *string) {
	t.Helper()

	err := stores.derived.SaveDiscovery(ctx, domain.RuleDiscovery{
		RuleID: stores.ruleID, Status: status, LastRunAt: lastRunAt, LastError: lastError,
	})
	if err != nil {
		t.Fatalf("failed to save discovery: %v", err)
	}
}

// timeAgo returns a pointer to now minus d.
func timeAgo(now time.Time, d time.Duration) *time.Time {
	ts := now.Add(-d)
	return &ts
}

// assertDerivedValues verifies that rows hold exactly the expected values, in
// any order.
func assertDerivedValues(t *testing.T, rows []domain.DerivedRule, expected ...string) {
	t.Helper()

	got := map[string]bool{}
	for _, row := range rows {
		got[row.Value] = true
	}

	if len(rows) != len(expected) {
		t.Fatalf("expected %d derived rules %v, got %d", len(expected), expected, len(rows))
	}

	for _, value := range expected {
		if !got[value] {
			t.Errorf("expected derived rule %q to exist", value)
		}
	}
}
