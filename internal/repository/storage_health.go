package repository

import (
	"context"
	"time"
)

type StorageCheck struct {
	BucketID   int       `json:"-"`
	Slot       time.Time `json:"slot"`
	CheckedAt  time.Time `json:"checked_at"`
	Success    bool      `json:"success"`
	DurationMS int       `json:"duration_ms"`
	Message    string    `json:"message,omitempty"`
}

type StorageCheckLease struct {
	ID    int
	Token string
}

type StorageHealth interface {
	Claim(context.Context, int, time.Time, time.Time, time.Duration) (StorageCheckLease, error)
	Complete(context.Context, StorageCheckLease, StorageCheck) error
	Release(context.Context, StorageCheckLease) error
	History(context.Context, time.Time) ([]StorageCheck, error)
	Prune(context.Context, time.Time) error
}
