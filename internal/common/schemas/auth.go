package schemas

import "time"

// LoginSchema declares the credentials sent to log in to the admin API.
type LoginSchema struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

// LoginOutputSchema declares the bearer token returned by a successful login
// and the time it stops being accepted.
type LoginOutputSchema struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}
