package domain

import (
	"errors"
	"testing"
)

func TestWrapPreservesKindMessageAndCause(t *testing.T) {
	cause := errors.New("connection refused")
	err := Wrap(KindUnavailable, "database unavailable", cause)
	if !IsKind(err, KindUnavailable) {
		t.Fatalf("IsKind() = false, want true")
	}
	if !errors.Is(err, cause) {
		t.Fatalf("errors.Is() = false, want wrapped cause")
	}
	if got, want := err.Error(), "database unavailable"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
}

func TestIsKindReturnsFalseForOrdinaryError(t *testing.T) {
	if IsKind(errors.New("plain"), KindNotFound) {
		t.Fatal("IsKind() = true, want false")
	}
}
