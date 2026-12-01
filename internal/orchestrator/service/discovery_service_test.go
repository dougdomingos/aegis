package service_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"dougdomingos.com/aegis/internal/orchestrator/domain"
	"dougdomingos.com/aegis/internal/orchestrator/service"
)

func TestDiscoveryService_RunDiscovery_WithRawHosts_StoresNormalizedValues(t *testing.T) {
	tests := map[string]struct {
		raw      []string
		expected []string
	}{
		"uppercase and trailing dot are normalized": {
			raw:      []string{"CDN.Example.com."},
			expected: []string{"cdn.example.com"},
		},
		"port is stripped": {
			raw:      []string{"cdn.example.com:8443"},
			expected: []string{"cdn.example.com"},
		},
		"underscore host is dropped": {
			raw:      []string{"bad_host.example.com"},
			expected: nil,
		},
		"ip literals are dropped": {
			raw:      []string{"10.0.0.1", "2606:4700::1", "[2606:4700::1]:443"},
			expected: nil,
		},
		"localhost is dropped": {
			raw:      []string{"localhost"},
			expected: nil,
		},
		"hosts covered by the parent are dropped": {
			raw:      []string{"www.site.test", "site.test"},
			expected: nil,
		},
		"off-site redirect kept": {
			raw:      []string{"www.example.org"},
			expected: []string{"www.example.org"},
		},
		"duplicates are stored once": {
			raw:      []string{"cdn.example.com", "CDN.example.com.", "cdn.example.com:443"},
			expected: []string{"cdn.example.com"},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			// Arrange
			ctx, env := arrangeDiscoveryServiceTest(t)
			env.discoverer.DiscoverFn = func(context.Context, string) ([]string, error) {
				return tc.raw, nil
			}

			// Act
			err := env.service.RunDiscovery(ctx, env.rule.ID)

			// Assert
			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}

			got := env.storedValues(t)
			if !reflect.DeepEqual(got, tc.expected) {
				t.Errorf("expected stored values %v, got %v", tc.expected, got)
			}
		})
	}
}

func TestDiscoveryService_RunDiscovery_WithChangedSet_NotifiesPolicy(t *testing.T) {
	// Arrange
	ctx, env := arrangeDiscoveryServiceTest(t)
	env.discoverer.DiscoverFn = func(context.Context, string) ([]string, error) {
		return []string{"cdn.example.com"}, nil
	}

	// Act
	err := env.service.RunDiscovery(ctx, env.rule.ID)

	// Assert
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if !logEquals(env.log, "notify_policy") {
		t.Errorf("expected a single policy notification, got %v", *env.log)
	}
}

func TestDiscoveryService_RunDiscovery_WithUnchangedSet_DoesNotNotify(t *testing.T) {
	// Arrange
	ctx, env := arrangeDiscoveryServiceTest(t)
	env.seedDerived(t, "cdn.example.com")
	env.discoverer.DiscoverFn = func(context.Context, string) ([]string, error) {
		return []string{"cdn.example.com"}, nil
	}

	// Act
	err := env.service.RunDiscovery(ctx, env.rule.ID)

	// Assert
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if len(*env.log) != 0 {
		t.Errorf("expected no notification, got %v", *env.log)
	}
}

func TestDiscoveryService_RunDiscovery_WithDiscovererError_SavesFailedAndKeepsSet(t *testing.T) {
	// Arrange
	ctx, env := arrangeDiscoveryServiceTest(t)
	env.seedDerived(t, "cdn.example.com")
	env.discoverer.DiscoverFn = func(context.Context, string) ([]string, error) {
		return nil, errors.New("timeout")
	}

	// Act
	err := env.service.RunDiscovery(ctx, env.rule.ID)

	// Assert
	if err == nil {
		t.Fatal("expected the discoverer error, got nil")
	}

	if got := env.storedValues(t); !reflect.DeepEqual(got, []string{"cdn.example.com"}) {
		t.Errorf("expected the set to be unchanged, got %v", got)
	}

	discovery := env.discovery(t)
	if discovery == nil || discovery.Status != domain.DiscoveryFailed {
		t.Fatalf("expected FAILED discovery, got %+v", discovery)
	}

	if discovery.LastError == nil || !strings.Contains(*discovery.LastError, "timeout") {
		t.Errorf("expected last error to contain %q, got %v", "timeout", discovery.LastError)
	}

	if len(*env.log) != 0 {
		t.Errorf("expected no notification, got %v", *env.log)
	}
}

func TestDiscoveryService_RunDiscovery_WithSuccess_SavesSucceeded(t *testing.T) {
	// Arrange
	ctx, env := arrangeDiscoveryServiceTest(t)

	// Act
	err := env.service.RunDiscovery(ctx, env.rule.ID)

	// Assert
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	discovery := env.discovery(t)
	if discovery == nil || discovery.Status != domain.DiscoverySucceeded {
		t.Fatalf("expected SUCCEEDED discovery, got %+v", discovery)
	}

	if discovery.LastRunAt == nil || !discovery.LastRunAt.Equal(env.now) {
		t.Errorf("expected LastRunAt %v, got %v", env.now, discovery.LastRunAt)
	}

	if discovery.LastRunAt != nil && discovery.LastRunAt.Location() != time.UTC {
		t.Errorf("expected LastRunAt in UTC, got %v", discovery.LastRunAt.Location())
	}

	if discovery.LastError != nil {
		t.Errorf("expected no last error, got %q", *discovery.LastError)
	}
}

func TestDiscoveryService_RunDiscovery_WithBlacklistPolicy_Skips(t *testing.T) {
	// Arrange
	ctx, env := arrangeDiscoveryServiceTest(t)
	blacklist, err := env.policies.Create(ctx, "blocked", domain.BlacklistPolicyType)
	if err != nil {
		t.Fatalf("failed to seed policy: %v", err)
	}

	rule, err := env.rules.Create(ctx, domain.Rule{PolicyID: blacklist.ID, Type: domain.DomainRuleType, Value: "bad.test"})
	if err != nil {
		t.Fatalf("failed to seed rule: %v", err)
	}

	// Act
	err = env.service.RunDiscovery(ctx, rule.ID)

	// Assert
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if env.discoverer.CallCount() != 0 {
		t.Errorf("expected no discovery, got %d calls", env.discoverer.CallCount())
	}
}

func TestDiscoveryService_RunDiscovery_WithIPRule_Skips(t *testing.T) {
	// Arrange
	ctx, env := arrangeDiscoveryServiceTest(t)
	rule, err := env.rules.Create(ctx, domain.Rule{PolicyID: env.policy.ID, Type: domain.IPRuleType, Value: "10.0.0.1"})
	if err != nil {
		t.Fatalf("failed to seed rule: %v", err)
	}

	// Act
	err = env.service.RunDiscovery(ctx, rule.ID)

	// Assert
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if env.discoverer.CallCount() != 0 {
		t.Errorf("expected no discovery, got %d calls", env.discoverer.CallCount())
	}
}

func TestDiscoveryService_RunDiscovery_WhenRuleDeletedMidRun_DoesNotNotify(t *testing.T) {
	// Arrange
	ctx, env := arrangeDiscoveryServiceTest(t)
	env.discoverer.DiscoverFn = func(context.Context, string) ([]string, error) {
		env.derived.SetMissing(env.rule.ID)
		return []string{"cdn.example.com"}, nil
	}

	// Act
	_ = env.service.RunDiscovery(ctx, env.rule.ID)

	// Assert
	if len(*env.log) != 0 {
		t.Errorf("expected no notification, got %v", *env.log)
	}
}

func TestDiscoveryService_RunDiscovery_WhenValueChangedMidRun_StoresNothingAndDoesNotNotify(t *testing.T) {
	tests := map[string]struct {
		discoverErr error
	}{
		"discoverer succeeds": {discoverErr: nil},
		"discoverer fails":    {discoverErr: errors.New("timeout")},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			// Arrange
			ctx, env := arrangeDiscoveryServiceTest(t)
			env.discoverer.DiscoverFn = func(context.Context, string) ([]string, error) {
				env.changeRuleValue(t, "new-site.test")
				return []string{"old-cdn.test"}, tc.discoverErr
			}

			// Act
			err := env.service.RunDiscovery(ctx, env.rule.ID)

			// Assert
			if err != nil {
				t.Errorf("expected a superseded run to return nil, got %v", err)
			}

			if got := env.storedValues(t); len(got) != 0 {
				t.Errorf("expected no derived values, got %v", got)
			}

			if discovery := env.discovery(t); discovery == nil || discovery.Status != domain.DiscoveryPending {
				t.Errorf("expected only the PENDING status of the start, got %+v", discovery)
			}

			if len(*env.log) != 0 {
				t.Errorf("expected no notification, got %v", *env.log)
			}
		})
	}
}

func TestDiscoveryService_ScheduleDiscovery_WhileRunning_RerunsOnceAfter(t *testing.T) {
	// Arrange
	ctx, env := arrangeDiscoveryServiceTest(t)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	env.discoverer.Block = make(chan struct{})
	env.service.Start(runCtx)
	env.service.ScheduleDiscovery(runCtx, env.rule.ID)
	waitFor(t, func() bool { return env.discoverer.CallCount() == 1 })

	// Act
	env.service.ScheduleDiscovery(runCtx, env.rule.ID)
	env.service.ScheduleDiscovery(runCtx, env.rule.ID)
	close(env.discoverer.Block)

	// Assert
	// Each run saves PENDING when it starts and SUCCEEDED when it ends, so
	// four saves mean that the rerun has finished.
	waitFor(t, func() bool { return env.derived.SaveCount() == 4 })

	if got := env.discoverer.CallCount(); got != 2 {
		t.Errorf("expected the running rule to run exactly twice, got %d", got)
	}
}

func TestDiscoveryService_EnqueueStale_WithFullQueue_LogsOneSummaryWarning(t *testing.T) {
	// Arrange
	ctx := context.Background()
	var buf bytes.Buffer
	derived := NewMockDerivedRuleStore()
	derived.StaleIDs = []int64{1, 2, 3}
	svc := service.NewDiscoveryService(
		derived, NewMockRuleStore(), NewMockPolicyStore(), &MockDiscoverer{}, nil,
		service.DiscoveryConfig{Refresh: time.Hour, Retry: time.Hour, QueueSize: 1},
		slog.New(slog.NewTextHandler(&buf, nil)),
		time.Now,
	)

	// Act
	err := svc.EnqueueStale(ctx)

	// Assert
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	output := buf.String()
	if got := strings.Count(output, "level=WARN"); got != 1 {
		t.Errorf("expected a single warning, got %d in %q", got, output)
	}

	if !strings.Contains(output, "dropped=2") {
		t.Errorf("expected the warning to report dropped=2, got %q", output)
	}
}

func TestDiscoveryService_ScheduleDiscovery_WithDuplicateRule_RunsOnce(t *testing.T) {
	// Arrange
	ctx, env := arrangeDiscoveryServiceTest(t)
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Act
	env.service.ScheduleDiscovery(runCtx, env.rule.ID)
	env.service.ScheduleDiscovery(runCtx, env.rule.ID)
	env.service.ScheduleDiscovery(runCtx, env.rule.ID)
	env.service.Start(runCtx)

	// Assert
	waitFor(t, func() bool {
		discovery := env.discovery(t)
		return discovery != nil && discovery.Status == domain.DiscoverySucceeded
	})

	if got := env.discoverer.CallCount(); got != 1 {
		t.Errorf("expected a single discovery run, got %d", got)
	}
}

func TestDiscoveryService_EnqueueStale_WithStaleRules_PassesCriteriaFromConfig(t *testing.T) {
	// Arrange
	ctx, env := arrangeDiscoveryServiceTest(t)
	env.derived.StaleIDs = []int64{env.rule.ID}

	// Act
	err := env.service.EnqueueStale(ctx)

	// Assert
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	expected := domain.StaleDiscoveryCriteria{
		SucceededBefore: env.now.Add(-24 * time.Hour),
		FailedBefore:    env.now.Add(-time.Hour),
		PendingBefore:   env.now.Add(-180 * time.Second),
	}

	if len(env.derived.StaleCriteria) != 1 || env.derived.StaleCriteria[0] != expected {
		t.Errorf("expected criteria %+v, got %+v", expected, env.derived.StaleCriteria)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	env.service.Start(runCtx)
	waitFor(t, func() bool {
		discovery := env.discovery(t)
		return discovery != nil && discovery.Status == domain.DiscoverySucceeded
	})
}

// discoveryEnv bundles the collaborators of a DiscoveryService scenario.
type discoveryEnv struct {
	service    *service.DiscoveryService
	derived    *MockDerivedRuleStore
	rules      *MockRuleStore
	policies   *MockPolicyStore
	discoverer *MockDiscoverer
	log        *[]string
	policy     *domain.Policy
	rule       *domain.Rule
	now        time.Time
}

// arrangeDiscoveryServiceTest seeds a WHITELIST policy with the DOMAIN rule
// site.test and builds the service over in-memory mocks.
func arrangeDiscoveryServiceTest(t *testing.T) (context.Context, *discoveryEnv) {
	t.Helper()

	ctx := context.Background()
	log := &[]string{}
	env := &discoveryEnv{
		derived:    NewMockDerivedRuleStore(),
		rules:      NewMockRuleStore(),
		policies:   NewMockPolicyStore(),
		discoverer: &MockDiscoverer{},
		log:        log,
		now:        time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
	}

	policy, err := env.policies.Create(ctx, "allowed", domain.WhitelistPolicyType)
	if err != nil {
		t.Fatalf("failed to seed policy: %v", err)
	}

	rule, err := env.rules.Create(ctx, domain.Rule{PolicyID: policy.ID, Type: domain.DomainRuleType, Value: "site.test"})
	if err != nil {
		t.Fatalf("failed to seed rule: %v", err)
	}

	env.policy, env.rule = policy, rule
	env.derived.RuleValueOf = func(ruleID int64) (string, bool) {
		current, err := env.rules.GetByID(context.Background(), ruleID)
		if err != nil || current == nil {
			return "", false
		}

		return current.Value, true
	}
	env.service = service.NewDiscoveryService(
		env.derived, env.rules, env.policies, env.discoverer,
		&MockPropagationNotifier{Log: log},
		service.DiscoveryConfig{
			Refresh:     24 * time.Hour,
			Tick:        time.Hour,
			Retry:       time.Hour,
			RuleTimeout: 90 * time.Second,
			Workers:     1,
			QueueSize:   8,
		},
		nil,
		func() time.Time { return env.now },
	)

	return ctx, env
}

// seedDerived stores values as the current derived set of the seeded rule.
func (env *discoveryEnv) seedDerived(t *testing.T, values ...string) {
	t.Helper()

	if _, err := env.derived.ReplaceForRule(context.Background(), env.rule.ID, env.rule.Value, values); err != nil {
		t.Fatalf("failed to seed derived rules: %v", err)
	}
}

// changeRuleValue updates the value of the seeded rule in the rule store, as
// an admin edit during a discovery run would.
func (env *discoveryEnv) changeRuleValue(t *testing.T, value string) {
	t.Helper()

	updated := *env.rule
	updated.Value = value
	if _, err := env.rules.Update(context.Background(), updated); err != nil {
		t.Fatalf("failed to update rule: %v", err)
	}
}

// storedValues returns the sorted derived values of the seeded rule.
func (env *discoveryEnv) storedValues(t *testing.T) []string {
	t.Helper()

	rows, err := env.derived.ListByRule(context.Background(), env.rule.ID)
	if err != nil {
		t.Fatalf("failed to list derived rules: %v", err)
	}

	var values []string
	for _, row := range rows {
		values = append(values, row.Value)
	}

	sort.Strings(values)
	return values
}

// discovery returns the discovery state of the seeded rule.
func (env *discoveryEnv) discovery(t *testing.T) *domain.RuleDiscovery {
	t.Helper()

	discovery, err := env.derived.GetDiscovery(context.Background(), env.rule.ID)
	if err != nil {
		t.Fatalf("failed to get discovery: %v", err)
	}

	return discovery
}

// waitFor polls cond until it holds, failing the test after two seconds.
func waitFor(t *testing.T, cond func() bool) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 2s")
		}

		time.Sleep(5 * time.Millisecond)
	}
}
