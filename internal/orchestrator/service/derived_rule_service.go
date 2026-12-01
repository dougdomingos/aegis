package service

import (
	"context"

	"dougdomingos.com/aegis/internal/common/errors"
	"dougdomingos.com/aegis/internal/common/schemas"
	"dougdomingos.com/aegis/internal/orchestrator/domain"
)

// DerivedRuleService provides the operations to inspect and curate the
// hostnames discovered for whitelisted DOMAIN rules.
type DerivedRuleService struct {
	// derived stores the derived rules and the discovery state of each rule.
	derived domain.DerivedRuleStore

	// rules resolves the rule that a request references.
	rules domain.RuleStore

	// policies resolves the policy that a request references.
	policies domain.PolicyStore

	// notifier is told when an exclusion changes what a policy ships. Nil
	// disables notifications.
	notifier PropagationNotifier

	// scheduler queues on-demand discovery runs. Nil disables on-demand
	// discovery.
	scheduler DiscoveryScheduler
}

// NewDerivedRuleService creates a new service instance. A nil notifier
// disables propagation notifications and a nil scheduler disables on-demand
// discovery.
func NewDerivedRuleService(derived domain.DerivedRuleStore, rules domain.RuleStore, policies domain.PolicyStore, notifier PropagationNotifier, scheduler DiscoveryScheduler) *DerivedRuleService {
	return &DerivedRuleService{derived: derived, rules: rules, policies: policies, notifier: notifier, scheduler: scheduler}
}

// ListDerivedRules returns the discovery state and every derived rule of a
// DOMAIN rule owned by a WHITELIST policy. Without a discovery row, the status
// is PENDING.
func (s *DerivedRuleService) ListDerivedRules(ctx context.Context, p schemas.ListDerivedRulesSchema) (*schemas.DerivedRulesOutputSchema, error) {
	rule, err := s.resolveDiscoverableRule(ctx, p.PolicyID, int64(p.RuleID))
	if err != nil {
		return nil, err
	}

	rows, err := s.derived.ListByRule(ctx, rule.ID)
	if err != nil {
		return nil, err
	}

	discovery, err := s.derived.GetDiscovery(ctx, rule.ID)
	if err != nil {
		return nil, err
	}

	output := &schemas.DerivedRulesOutputSchema{
		RuleID:  rule.ID,
		Status:  domain.DiscoveryPending,
		Domains: make([]schemas.DerivedRuleOutputSchema, len(rows)),
	}

	if discovery != nil {
		output.Status = discovery.Status
		output.LastRunAt = discovery.LastRunAt
		output.LastError = discovery.LastError
	}

	for i, row := range rows {
		output.Domains[i] = schemas.DerivedRuleOutputSchema{
			ID:           row.ID,
			Value:        row.Value,
			Excluded:     row.Excluded,
			DiscoveredAt: row.DiscoveredAt,
		}
	}

	return output, nil
}

// ExcludeDerivedRule removes a derived rule from enforcement. The derived rule
// must belong to the referenced rule.
func (s *DerivedRuleService) ExcludeDerivedRule(ctx context.Context, p schemas.ExcludeDerivedRuleSchema) error {
	rule, err := s.resolveDiscoverableRule(ctx, p.PolicyID, int64(p.RuleID))
	if err != nil {
		return err
	}

	row, err := s.derived.GetByID(ctx, p.ID)
	if err != nil {
		return err
	}

	if row == nil || row.RuleID != rule.ID {
		return errors.ErrDerivedRuleNotFound
	}

	if err := s.derived.Exclude(ctx, row.ID); err != nil {
		return err
	}

	if s.notifier != nil {
		s.notifier.NotifyPolicy(ctx, rule.PolicyID)
	}

	return nil
}

// TriggerDiscovery queues a discovery run for the referenced rule. It returns
// ErrDiscoveryDisabled when no scheduler is configured.
func (s *DerivedRuleService) TriggerDiscovery(ctx context.Context, p schemas.TriggerDiscoverySchema) error {
	rule, err := s.resolveDiscoverableRule(ctx, p.PolicyID, int64(p.RuleID))
	if err != nil {
		return err
	}

	if s.scheduler == nil {
		return errors.ErrDiscoveryDisabled
	}

	s.scheduler.ScheduleDiscovery(ctx, rule.ID)

	return nil
}

// resolveDiscoverableRule retrieves a rule owned by the policy and checks that
// discovery applies to it: a DOMAIN rule of a WHITELIST policy.
func (s *DerivedRuleService) resolveDiscoverableRule(ctx context.Context, policyID, ruleID int64) (*domain.Rule, error) {
	policy, err := s.policies.GetByID(ctx, policyID)
	if err != nil {
		return nil, err
	}

	if policy == nil {
		return nil, errors.ErrPolicyNotFound
	}

	rule, err := s.rules.GetByID(ctx, ruleID)
	if err != nil {
		return nil, err
	}

	if rule == nil || rule.PolicyID != policyID {
		return nil, errors.ErrRuleNotFound
	}

	if rule.Type != domain.DomainRuleType || policy.Type != domain.WhitelistPolicyType {
		return nil, errors.ErrDiscoveryNotApplicable
	}

	return rule, nil
}
