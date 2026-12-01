package service_test

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"dougdomingos.com/aegis/internal/orchestrator/domain"
)

// MockDerivedRuleStore provides an in-memory implementation of
// domain.DerivedRuleStore for testing service operations. It is safe for
// concurrent use, since discovery workers run in their own goroutines.
//
// StoreErr makes every method fail, and MissingRules simulates rules deleted
// from the database: ReplaceForRule errors for them. RuleValueOf, when set,
// lets ReplaceForRule check the expected value of a rule, as the real store
// does.
type MockDerivedRuleStore struct {
	mu           sync.Mutex
	derived      map[int64][]domain.DerivedRule
	discoveries  map[int64]domain.RuleDiscovery
	nextID       int64
	StoreErr     error
	MissingRules map[int64]bool

	// PolicyOfRule maps a rule ID to its owning policy ID, so
	// ListActiveByPolicy can resolve which rows belong to a policy.
	PolicyOfRule map[int64]int64

	// StaleIDs is returned by ListStaleDiscoveries.
	StaleIDs []int64

	// StaleCriteria records the criteria of every ListStaleDiscoveries call.
	StaleCriteria []domain.StaleDiscoveryCriteria

	// RuleValueOf, when set, returns the current value of a rule. A value that
	// differs from the expected one makes ReplaceForRule return
	// domain.ErrRuleValueChanged without writing anything.
	RuleValueOf func(ruleID int64) (string, bool)

	// saved records every SaveDiscovery call, in order.
	saved []domain.RuleDiscovery
}

var _ domain.DerivedRuleStore = (*MockDerivedRuleStore)(nil)

// NewMockDerivedRuleStore initializes a new MockDerivedRuleStore instance.
func NewMockDerivedRuleStore() *MockDerivedRuleStore {
	return &MockDerivedRuleStore{
		derived:      make(map[int64][]domain.DerivedRule),
		discoveries:  make(map[int64]domain.RuleDiscovery),
		MissingRules: make(map[int64]bool),
		PolicyOfRule: make(map[int64]int64),
	}
}

// SetMissing marks a rule as deleted, safely for concurrent use.
func (mock *MockDerivedRuleStore) SetMissing(ruleID int64) {
	mock.mu.Lock()
	defer mock.mu.Unlock()

	mock.MissingRules[ruleID] = true
}

// ReplaceForRule synchronizes the derived rules of a rule, mirroring the real
// store: excluded rows are untouched and changed reports only non-excluded
// inserts or deletes. When RuleValueOf is set and reports a value other than
// expectedValue, it returns domain.ErrRuleValueChanged and writes nothing.
func (mock *MockDerivedRuleStore) ReplaceForRule(ctx context.Context, ruleID int64, expectedValue string, values []string) (bool, error) {
	mock.mu.Lock()
	defer mock.mu.Unlock()

	if mock.StoreErr != nil {
		return false, mock.StoreErr
	}

	if mock.MissingRules[ruleID] {
		return false, fmt.Errorf("rule with id %d not found", ruleID)
	}

	if mock.RuleValueOf != nil {
		if value, ok := mock.RuleValueOf(ruleID); ok && value != expectedValue {
			return false, domain.ErrRuleValueChanged
		}
	}

	wanted := make(map[string]struct{}, len(values))
	for _, value := range values {
		wanted[value] = struct{}{}
	}

	changed := false
	known := make(map[string]struct{})
	kept := make([]domain.DerivedRule, 0)

	for _, row := range mock.derived[ruleID] {
		known[row.Value] = struct{}{}

		if _, keep := wanted[row.Value]; keep || row.Excluded {
			kept = append(kept, row)
			continue
		}

		changed = true
	}

	for value := range wanted {
		if _, present := known[value]; present {
			continue
		}

		mock.nextID++
		kept = append(kept, domain.DerivedRule{
			ID:           mock.nextID,
			RuleID:       ruleID,
			Value:        value,
			DiscoveredAt: time.Now(),
		})
		changed = true
	}

	mock.derived[ruleID] = kept
	return changed, nil
}

// ListByRule retrieves every derived rule of a rule.
func (mock *MockDerivedRuleStore) ListByRule(ctx context.Context, ruleID int64) ([]domain.DerivedRule, error) {
	mock.mu.Lock()
	defer mock.mu.Unlock()

	if mock.StoreErr != nil {
		return nil, mock.StoreErr
	}

	return append([]domain.DerivedRule(nil), mock.derived[ruleID]...), nil
}

// ListActiveByPolicy returns the non-excluded derived rules of the rules mapped
// to the policy in PolicyOfRule, ordered by value. As in the real store, an
// exclusion is policy-wide: a value excluded under any rule of the policy is
// omitted for every rule of the policy.
func (mock *MockDerivedRuleStore) ListActiveByPolicy(ctx context.Context, policyID int64) ([]domain.DerivedRule, error) {
	mock.mu.Lock()
	defer mock.mu.Unlock()

	if mock.StoreErr != nil {
		return nil, mock.StoreErr
	}

	excluded := make(map[string]struct{})
	for ruleID, rows := range mock.derived {
		if mock.PolicyOfRule[ruleID] != policyID {
			continue
		}

		for _, row := range rows {
			if row.Excluded {
				excluded[row.Value] = struct{}{}
			}
		}
	}

	var active []domain.DerivedRule
	for ruleID, rows := range mock.derived {
		if mock.PolicyOfRule[ruleID] != policyID {
			continue
		}

		for _, row := range rows {
			if _, skip := excluded[row.Value]; !skip {
				active = append(active, row)
			}
		}
	}

	sort.Slice(active, func(i, j int) bool { return active[i].Value < active[j].Value })

	return active, nil
}

// GetByID retrieves a derived rule by ID.
func (mock *MockDerivedRuleStore) GetByID(ctx context.Context, id int64) (*domain.DerivedRule, error) {
	mock.mu.Lock()
	defer mock.mu.Unlock()

	if mock.StoreErr != nil {
		return nil, mock.StoreErr
	}

	for _, rows := range mock.derived {
		for _, row := range rows {
			if row.ID == id {
				found := row
				return &found, nil
			}
		}
	}

	return nil, nil
}

// Exclude marks a derived rule as excluded.
func (mock *MockDerivedRuleStore) Exclude(ctx context.Context, id int64) error {
	mock.mu.Lock()
	defer mock.mu.Unlock()

	if mock.StoreErr != nil {
		return mock.StoreErr
	}

	for ruleID, rows := range mock.derived {
		for i, row := range rows {
			if row.ID == id {
				mock.derived[ruleID][i].Excluded = true
				return nil
			}
		}
	}

	return fmt.Errorf("derived rule with id %d not found", id)
}

// GetDiscovery retrieves the discovery state of a rule.
func (mock *MockDerivedRuleStore) GetDiscovery(ctx context.Context, ruleID int64) (*domain.RuleDiscovery, error) {
	mock.mu.Lock()
	defer mock.mu.Unlock()

	if mock.StoreErr != nil {
		return nil, mock.StoreErr
	}

	discovery, exists := mock.discoveries[ruleID]
	if !exists {
		return nil, nil
	}

	return &discovery, nil
}

// SaveDiscovery upserts the discovery state of a rule.
func (mock *MockDerivedRuleStore) SaveDiscovery(ctx context.Context, discovery domain.RuleDiscovery) error {
	mock.mu.Lock()
	defer mock.mu.Unlock()

	if mock.StoreErr != nil {
		return mock.StoreErr
	}

	mock.discoveries[discovery.RuleID] = discovery
	mock.saved = append(mock.saved, discovery)
	return nil
}

// SaveCount returns the number of SaveDiscovery calls so far, safely for
// concurrent use.
func (mock *MockDerivedRuleStore) SaveCount() int {
	mock.mu.Lock()
	defer mock.mu.Unlock()

	return len(mock.saved)
}

// ListStaleDiscoveries records the criteria and returns StaleIDs.
func (mock *MockDerivedRuleStore) ListStaleDiscoveries(ctx context.Context, criteria domain.StaleDiscoveryCriteria) ([]int64, error) {
	mock.mu.Lock()
	defer mock.mu.Unlock()

	mock.StaleCriteria = append(mock.StaleCriteria, criteria)

	if mock.StoreErr != nil {
		return nil, mock.StoreErr
	}

	return append([]int64(nil), mock.StaleIDs...), nil
}
