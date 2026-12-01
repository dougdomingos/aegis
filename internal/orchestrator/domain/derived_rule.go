package domain

import (
	"context"
	"errors"
	"time"
)

// ErrRuleValueChanged is returned by DerivedRuleStore.ReplaceForRule when the
// value of the rule no longer matches the value that was discovered, because
// the rule was updated while the discovery ran. Nothing is written in that
// case, so the hosts of the old value never land under the new one.
var ErrRuleValueChanged = errors.New("rule value changed during discovery")

// DiscoveryStatus represents the outcome of a resource discovery run.
type DiscoveryStatus string

const (
	// DiscoveryPending identifies a discovery that is queued or running.
	DiscoveryPending DiscoveryStatus = "PENDING"

	// DiscoverySucceeded identifies a discovery that finished successfully.
	DiscoverySucceeded DiscoveryStatus = "SUCCEEDED"

	// DiscoveryFailed identifies a discovery that finished with an error.
	DiscoveryFailed DiscoveryStatus = "FAILED"
)

// DerivedRule represents a hostname discovered while loading the site of a
// whitelisted DOMAIN rule.
type DerivedRule struct {

	// ID is the unique identifier of the derived rule, assigned at creation.
	ID int64

	// RuleID is the identifier of the rule the hostname was discovered from.
	RuleID int64

	// Value is the discovered hostname.
	Value string

	// Excluded tells whether the hostname was removed from enforcement by an
	// operator. Excluded rows are never shipped nor overwritten by discovery.
	Excluded bool

	// DiscoveredAt is the timestamp when the hostname was first discovered.
	DiscoveredAt time.Time
}

// RuleDiscovery tracks the state of the latest discovery run of a rule.
type RuleDiscovery struct {

	// RuleID is the identifier of the rule being discovered.
	RuleID int64

	// Status is the outcome of the latest run.
	Status DiscoveryStatus

	// LastRunAt is the UTC timestamp when the latest run started or finished.
	// Nil if the rule never ran.
	LastRunAt *time.Time

	// LastError is the error message of the latest failed run, if any.
	LastError *string
}

// StaleDiscoveryCriteria defines, per status, the instant before which a
// discovery is considered stale.
type StaleDiscoveryCriteria struct {

	// SucceededBefore marks SUCCEEDED discoveries older than it as stale.
	SucceededBefore time.Time

	// FailedBefore marks FAILED discoveries older than it as stale.
	FailedBefore time.Time

	// PendingBefore marks PENDING discoveries older than it (or never run) as
	// stale.
	PendingBefore time.Time
}

// DerivedRuleStore declares the required operations that any storage service
// must implement to manage derived rule persistence.
type DerivedRuleStore interface {

	// ReplaceForRule synchronizes the derived rules of a rule with values, in a
	// single transaction. It inserts missing values and deletes non-excluded
	// rows absent from values; excluded rows are never touched. It returns
	// changed=true if, and only if, a non-excluded row was inserted or deleted,
	// and bumps the owning policy version only in that case. It returns an
	// error if the rule does not exist, even when values is empty. It returns
	// ErrRuleValueChanged, and writes nothing, if the current value of the
	// rule differs from expectedValue, the value that values were discovered
	// from; the check runs inside the same transaction.
	ReplaceForRule(ctx context.Context, ruleID int64, expectedValue string, values []string) (bool, error)

	// ListByRule retrieves every derived rule (excluded or not) of a rule.
	ListByRule(ctx context.Context, ruleID int64) ([]DerivedRule, error)

	// ListActiveByPolicy retrieves the non-excluded derived rules of every rule
	// of the policy, ordered by value. An exclusion is policy-wide: a value
	// that is excluded under any rule of the policy is omitted, even when
	// another rule of the same policy holds it as non-excluded.
	ListActiveByPolicy(ctx context.Context, policyID int64) ([]DerivedRule, error)

	// GetByID retrieves the derived rule whose ID matches the provided
	// argument, or nil if it does not exist.
	GetByID(ctx context.Context, id int64) (*DerivedRule, error)

	// Exclude marks the derived rule as excluded and bumps the owning policy
	// version, only if it is not already excluded. It returns an error if the
	// ID does not exist.
	Exclude(ctx context.Context, id int64) error

	// GetDiscovery retrieves the discovery state of a rule, or nil if the rule
	// has none.
	GetDiscovery(ctx context.Context, ruleID int64) (*RuleDiscovery, error)

	// SaveDiscovery upserts the discovery state of a rule.
	SaveDiscovery(ctx context.Context, discovery RuleDiscovery) error

	// ListStaleDiscoveries retrieves the IDs of the DOMAIN rules of WHITELIST
	// policies that need a discovery run: those with no discovery row, SUCCEEDED
	// with last_run_at before SucceededBefore, FAILED with last_run_at before
	// FailedBefore, or PENDING with no last_run_at or one before PendingBefore.
	ListStaleDiscoveries(ctx context.Context, criteria StaleDiscoveryCriteria) ([]int64, error)
}
