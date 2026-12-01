package schemas

import (
	"time"

	"dougdomingos.com/aegis/internal/orchestrator/domain"
)

// ListDerivedRulesSchema declares the required fields to list the derived rules
// of a rule.
type ListDerivedRulesSchema struct {
	PolicyID int64 `json:"-"`
	RuleID   int   `json:"-"`
}

// ExcludeDerivedRuleSchema declares the required fields to exclude a derived
// rule from enforcement.
type ExcludeDerivedRuleSchema struct {
	PolicyID int64 `json:"-"`
	RuleID   int   `json:"-"`
	ID       int64 `json:"-"`
}

// TriggerDiscoverySchema declares the required fields to request a discovery
// run for a rule.
type TriggerDiscoverySchema struct {
	PolicyID int64 `json:"-"`
	RuleID   int   `json:"-"`
}

// DerivedRuleOutputSchema declares the fields exposed for a derived rule.
type DerivedRuleOutputSchema struct {
	ID           int64     `json:"id"`
	Value        string    `json:"value"`
	Excluded     bool      `json:"excluded"`
	DiscoveredAt time.Time `json:"discovered_at"`
}

// DerivedRulesOutputSchema declares the discovery state of a rule along with
// its derived rules.
type DerivedRulesOutputSchema struct {
	RuleID    int64                     `json:"rule_id"`
	Status    domain.DiscoveryStatus    `json:"status"`
	LastRunAt *time.Time                `json:"last_run_at,omitempty"`
	LastError *string                   `json:"last_error,omitempty"`
	Domains   []DerivedRuleOutputSchema `json:"domains"`
}
