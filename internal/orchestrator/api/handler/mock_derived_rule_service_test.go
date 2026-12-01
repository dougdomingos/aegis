package handler_test

import (
	"context"

	"dougdomingos.com/aegis/internal/common/schemas"
)

// ============================================================================
// Service mock
// ============================================================================

// mockDerivedRuleService provides an injectable implementation of
// handler.DerivedRuleServiceInterface for testing derived rule handler
// scenarios.
type mockDerivedRuleService struct {
	listFn    func(ctx context.Context, p schemas.ListDerivedRulesSchema) (*schemas.DerivedRulesOutputSchema, error)
	excludeFn func(ctx context.Context, p schemas.ExcludeDerivedRuleSchema) error
	triggerFn func(ctx context.Context, p schemas.TriggerDiscoverySchema) error
}

func (m *mockDerivedRuleService) ListDerivedRules(ctx context.Context, p schemas.ListDerivedRulesSchema) (*schemas.DerivedRulesOutputSchema, error) {
	return m.listFn(ctx, p)
}

func (m *mockDerivedRuleService) ExcludeDerivedRule(ctx context.Context, p schemas.ExcludeDerivedRuleSchema) error {
	return m.excludeFn(ctx, p)
}

func (m *mockDerivedRuleService) TriggerDiscovery(ctx context.Context, p schemas.TriggerDiscoverySchema) error {
	return m.triggerFn(ctx, p)
}
