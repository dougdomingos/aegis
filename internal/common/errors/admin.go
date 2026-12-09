package errors

import "errors"

var (
	// ErrAdminTokenInvalid is returned when an admin bearer token is malformed,
	// forged, issued by someone else or expired.
	ErrAdminTokenInvalid = errors.New("invalid admin token")

	// ErrInvalidLogin is returned when the admin login credentials do not
	// match the configured ones.
	ErrInvalidLogin = errors.New("invalid username or password")
)
