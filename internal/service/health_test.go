package service

import (
	"context"
	"errors"
	"testing"

	"oneimg/internal/domain"
)

type healthRepositoryFake struct{ err error }

func (f healthRepositoryFake) Ping(context.Context) error { return f.err }

func TestHealthServiceReturnsHealthyDatabase(t *testing.T) {
	result, err := NewHealthService(healthRepositoryFake{}).Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "ok" || result.Database != "ok" {
		t.Fatalf("result = %#v, want healthy", result)
	}
}

func TestHealthServiceMapsDatabaseFailureToUnavailable(t *testing.T) {
	_, err := NewHealthService(healthRepositoryFake{err: errors.New("down")}).Check(context.Background())
	if !domain.IsKind(err, domain.KindUnavailable) {
		t.Fatalf("error = %v, want unavailable domain error", err)
	}
}
