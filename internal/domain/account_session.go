package domain

import "time"

// AccountSession is the safe, browser-facing projection of a persisted session.
// ID is a one-way handle derived from the session token; the bearer token
// itself and the stored session payload never leave the server.
type AccountSession struct {
	ID        string
	CreatedAt time.Time
	ExpiresAt time.Time
	Current   bool
}
