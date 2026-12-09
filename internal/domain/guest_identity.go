package domain

import "time"

// GuestIdentity is a browser-scoped guest owner. The credential hash is never
// part of the domain model exposed to callers.
type GuestIdentity struct {
	ID        int
	OwnerKey  string
	ExpiresAt time.Time
}
