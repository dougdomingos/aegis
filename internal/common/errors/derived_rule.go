package errors

import "errors"

var (
	// ErrDerivedRuleNotFound is returned when the requested derived rule is not
	// found within the database, or belongs to another rule.
	ErrDerivedRuleNotFound = errors.New("requested derived rule not found")

	// ErrDiscoveryNotApplicable is returned when discovery is requested for a
	// rule that is not a DOMAIN rule of a WHITELIST policy.
	ErrDiscoveryNotApplicable = errors.New("discovery only applies to DOMAIN rules of WHITELIST policies")

	// ErrDiscoveryDisabled is returned when discovery is requested while the
	// feature is turned off.
	ErrDiscoveryDisabled = errors.New("resource discovery is disabled")
)
