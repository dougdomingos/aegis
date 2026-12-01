package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	apiErrors "dougdomingos.com/aegis/internal/common/errors"
	"dougdomingos.com/aegis/internal/common/schemas"
	"dougdomingos.com/aegis/internal/orchestrator/domain"
	"dougdomingos.com/aegis/internal/orchestrator/service"
)

func TestDerivedRuleService_ListDerivedRules_WithRows_ReturnsStatusAndDomains(t *testing.T) {
	// Arrange
	ctx, env, svc := arrangeDerivedRuleServiceTest(t, nil)
	if _, err := env.derived.ReplaceForRule(ctx, env.rule.ID, env.rule.Value, []string{"cdn.example.com", "api.example.com"}); err != nil {
		t.Fatalf("failed to seed derived rules: %v", err)
	}

	lastRun := time.Now().UTC()
	lastErr := "boom"
	if err := env.derived.SaveDiscovery(ctx, domain.RuleDiscovery{
		RuleID: env.rule.ID, Status: domain.DiscoveryFailed, LastRunAt: &lastRun, LastError: &lastErr,
	}); err != nil {
		t.Fatalf("failed to seed discovery: %v", err)
	}

	// Act
	got, err := svc.ListDerivedRules(ctx, schemas.ListDerivedRulesSchema{PolicyID: env.policyID, RuleID: int(env.rule.ID)})

	// Assert
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if got.RuleID != env.rule.ID || got.Status != domain.DiscoveryFailed {
		t.Errorf("unexpected rule id/status: %d/%s", got.RuleID, got.Status)
	}

	if got.LastRunAt == nil || !got.LastRunAt.Equal(lastRun) {
		t.Errorf("expected last run %v, got %v", lastRun, got.LastRunAt)
	}

	if got.LastError == nil || *got.LastError != lastErr {
		t.Errorf("expected last error %q, got %v", lastErr, got.LastError)
	}

	if len(got.Domains) != 2 {
		t.Fatalf("expected 2 domains, got %d", len(got.Domains))
	}

	stored, _ := env.derived.ListByRule(ctx, env.rule.ID)
	for i, output := range got.Domains {
		if mapOutputToDerivedRules(output) != stored[i].Value {
			t.Errorf("domain %d: expected %q, got %q", i, stored[i].Value, output.Value)
		}
	}
}

func TestDerivedRuleService_ListDerivedRules_WithoutDiscovery_ReturnsPendingAndEmptyDomains(t *testing.T) {
	ctx, env, svc := arrangeDerivedRuleServiceTest(t, nil)

	got, err := svc.ListDerivedRules(ctx, schemas.ListDerivedRulesSchema{PolicyID: env.policyID, RuleID: int(env.rule.ID)})

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if got.Status != domain.DiscoveryPending {
		t.Errorf("expected status %s, got %s", domain.DiscoveryPending, got.Status)
	}

	if got.Domains == nil || len(got.Domains) != 0 {
		t.Errorf("expected non-nil empty domains, got %#v", got.Domains)
	}
}

func TestDerivedRuleService_ListDerivedRules_WithForeignRule_ReturnsRuleNotFound(t *testing.T) {
	ctx, env, svc := arrangeDerivedRuleServiceTest(t, nil)
	other, err := env.policies.Create(ctx, "Other", domain.WhitelistPolicyType)
	if err != nil {
		t.Fatalf("failed to seed policy: %v", err)
	}

	_, err = svc.ListDerivedRules(ctx, schemas.ListDerivedRulesSchema{PolicyID: other.ID, RuleID: int(env.rule.ID)})

	if !errors.Is(err, apiErrors.ErrRuleNotFound) {
		t.Errorf("expected ErrRuleNotFound, got %v", err)
	}
}

func TestDerivedRuleService_ListDerivedRules_WithIPRule_ReturnsNotApplicable(t *testing.T) {
	ctx, env, svc := arrangeDerivedRuleServiceTest(t, nil)
	ipRule := seedRule(t, ctx, env.rules, domain.NewIPRule("10.0.0.1").WithPolicy(env.policyID).Build())

	_, err := svc.ListDerivedRules(ctx, schemas.ListDerivedRulesSchema{PolicyID: env.policyID, RuleID: int(ipRule.ID)})

	if !errors.Is(err, apiErrors.ErrDiscoveryNotApplicable) {
		t.Errorf("expected ErrDiscoveryNotApplicable, got %v", err)
	}
}

func TestDerivedRuleService_ExcludeDerivedRule_WithOwnedRow_Excludes(t *testing.T) {
	ctx, env, svc := arrangeDerivedRuleServiceTest(t, nil)
	row := seedDerived(t, ctx, env, env.rule.ID, "cdn.example.com")

	err := svc.ExcludeDerivedRule(ctx, schemas.ExcludeDerivedRuleSchema{PolicyID: env.policyID, RuleID: int(env.rule.ID), ID: row.ID})

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	got, _ := env.derived.GetByID(ctx, row.ID)
	if got == nil || !got.Excluded {
		t.Errorf("expected derived rule to be excluded, got %+v", got)
	}
}

func TestDerivedRuleService_ExcludeDerivedRule_WithRowOfOtherRule_ReturnsDerivedNotFound(t *testing.T) {
	ctx, env, svc := arrangeDerivedRuleServiceTest(t, nil)
	otherRule := seedRule(t, ctx, env.rules, domain.NewDomainRule("other.com").WithPolicy(env.policyID).Build())
	row := seedDerived(t, ctx, env, otherRule.ID, "cdn.other.com")

	err := svc.ExcludeDerivedRule(ctx, schemas.ExcludeDerivedRuleSchema{PolicyID: env.policyID, RuleID: int(env.rule.ID), ID: row.ID})

	if !errors.Is(err, apiErrors.ErrDerivedRuleNotFound) {
		t.Errorf("expected ErrDerivedRuleNotFound, got %v", err)
	}

	missing := svc.ExcludeDerivedRule(ctx, schemas.ExcludeDerivedRuleSchema{PolicyID: env.policyID, RuleID: int(env.rule.ID), ID: 9999})
	if !errors.Is(missing, apiErrors.ErrDerivedRuleNotFound) {
		t.Errorf("expected ErrDerivedRuleNotFound for missing row, got %v", missing)
	}
}

func TestDerivedRuleService_ExcludeDerivedRule_WithOwnedRow_NotifiesPolicy(t *testing.T) {
	notifier := &MockPropagationNotifier{}
	ctx, env, svc := arrangeNotifiedDerivedRuleServiceTest(t, notifier, nil)
	row := seedDerived(t, ctx, env, env.rule.ID, "cdn.example.com")

	err := svc.ExcludeDerivedRule(ctx, schemas.ExcludeDerivedRuleSchema{PolicyID: env.policyID, RuleID: int(env.rule.ID), ID: row.ID})

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if len(notifier.NotifiedPolicyIDs) != 1 || notifier.NotifiedPolicyIDs[0] != env.policyID {
		t.Errorf("expected one notification for policy %d, got %v", env.policyID, notifier.NotifiedPolicyIDs)
	}
}

func TestDerivedRuleService_ExcludeDerivedRule_WithRowOfOtherRule_DoesNotNotify(t *testing.T) {
	notifier := &MockPropagationNotifier{}
	ctx, env, svc := arrangeNotifiedDerivedRuleServiceTest(t, notifier, nil)
	otherRule := seedRule(t, ctx, env.rules, domain.NewDomainRule("other.com").WithPolicy(env.policyID).Build())
	row := seedDerived(t, ctx, env, otherRule.ID, "cdn.other.com")

	err := svc.ExcludeDerivedRule(ctx, schemas.ExcludeDerivedRuleSchema{PolicyID: env.policyID, RuleID: int(env.rule.ID), ID: row.ID})

	if !errors.Is(err, apiErrors.ErrDerivedRuleNotFound) {
		t.Errorf("expected ErrDerivedRuleNotFound, got %v", err)
	}

	if len(notifier.NotifiedPolicyIDs) != 0 {
		t.Errorf("expected no notification, got %v", notifier.NotifiedPolicyIDs)
	}
}

func TestDerivedRuleService_TriggerDiscovery_WithScheduler_Schedules(t *testing.T) {
	scheduler := &recordingScheduler{}
	ctx, env, svc := arrangeDerivedRuleServiceTest(t, scheduler)

	err := svc.TriggerDiscovery(ctx, schemas.TriggerDiscoverySchema{PolicyID: env.policyID, RuleID: int(env.rule.ID)})

	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if len(scheduler.IDs) != 1 || scheduler.IDs[0] != env.rule.ID {
		t.Errorf("expected rule %d scheduled once, got %v", env.rule.ID, scheduler.IDs)
	}
}

func TestDerivedRuleService_TriggerDiscovery_WithoutScheduler_ReturnsDisabled(t *testing.T) {
	ctx, env, svc := arrangeDerivedRuleServiceTest(t, nil)

	err := svc.TriggerDiscovery(ctx, schemas.TriggerDiscoverySchema{PolicyID: env.policyID, RuleID: int(env.rule.ID)})

	if !errors.Is(err, apiErrors.ErrDiscoveryDisabled) {
		t.Errorf("expected ErrDiscoveryDisabled, got %v", err)
	}
}

// ============================================================================
// Helpers
// ============================================================================

// derivedRuleServiceEnv groups the collaborators of a derived rule service
// test.
type derivedRuleServiceEnv struct {
	derived  *MockDerivedRuleStore
	rules    *MockRuleStore
	policies *MockPolicyStore
	policyID int64
	rule     *domain.Rule
}

// arrangeDerivedRuleServiceTest initializes a service over mocked stores with
// a WHITELIST policy owning one DOMAIN rule. A nil scheduler disables
// discovery.
func arrangeDerivedRuleServiceTest(t *testing.T, scheduler service.DiscoveryScheduler) (context.Context, *derivedRuleServiceEnv, *service.DerivedRuleService) {
	t.Helper()

	return arrangeNotifiedDerivedRuleServiceTest(t, nil, scheduler)
}

// arrangeNotifiedDerivedRuleServiceTest is arrangeDerivedRuleServiceTest with
// a propagation notifier. A nil notifier disables notifications.
func arrangeNotifiedDerivedRuleServiceTest(t *testing.T, notifier service.PropagationNotifier, scheduler service.DiscoveryScheduler) (context.Context, *derivedRuleServiceEnv, *service.DerivedRuleService) {
	t.Helper()

	ctx := context.Background()
	env := &derivedRuleServiceEnv{
		derived:  NewMockDerivedRuleStore(),
		rules:    NewMockRuleStore(),
		policies: NewMockPolicyStore(),
	}

	policy, err := env.policies.Create(ctx, "Whitelist", domain.WhitelistPolicyType)
	if err != nil {
		t.Fatalf("failed to seed policy: %v", err)
	}

	env.policyID = policy.ID
	env.rule = seedRule(t, ctx, env.rules, domain.NewDomainRule("example.com").WithPolicy(policy.ID).Build())

	return ctx, env, service.NewDerivedRuleService(env.derived, env.rules, env.policies, notifier, scheduler)
}

// seedDerived inserts one derived rule for the rule and returns it.
func seedDerived(t *testing.T, ctx context.Context, env *derivedRuleServiceEnv, ruleID int64, value string) domain.DerivedRule {
	t.Helper()

	if _, err := env.derived.ReplaceForRule(ctx, ruleID, "", []string{value}); err != nil {
		t.Fatalf("failed to seed derived rule: %v", err)
	}

	rows, err := env.derived.ListByRule(ctx, ruleID)
	if err != nil || len(rows) == 0 {
		t.Fatalf("failed to read seeded derived rule: %v", err)
	}

	return rows[0]
}

// mapOutputToDerivedRules maps the DerivedRuleOutputSchema to the hostname it
// carries, the value compared against the stored derived rules.
func mapOutputToDerivedRules(output schemas.DerivedRuleOutputSchema) string {
	return output.Value
}
