package service

import (
	"testing"
	"time"

	"oneimg/internal/domain"
)

func TestStatsPeriodsUseLocalCalendar(t *testing.T) {
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 3, 8, 13, 0, 0, 0, location)
	day := statsPeriods("day", now)
	if len(day) != 30 || day[29].Label != "2026-03-08" || day[29].End.Sub(day[29].Start) != 23*time.Hour {
		t.Fatalf("day periods across DST: %v", day)
	}
	week := statsPeriods("week", now)
	if len(week) != 12 || week[11].Label != "2026-03-02" || week[11].End.Day() != 9 {
		t.Fatalf("Sunday week boundary: %v", week)
	}
	month := statsPeriods("month", now)
	if len(month) != 12 || month[0].Label != "2025-04" || month[11].Label != "2026-03" {
		t.Fatalf("month periods: %v", month)
	}
}

func TestStatsScopeKeepsGuestIdentity(t *testing.T) {
	principal := domain.Principal{UserID: -200, Role: domain.RoleGuest, Username: "c9795a47-65b2-4eaa-ab42-4d38946f0440"}
	filter, err := statsScope(principal)
	if err != nil || filter.OwnerID == nil || *filter.OwnerID != principal.UserID || filter.OwnerUUID != principal.Username {
		t.Fatalf("guest scope = %#v, %v", filter, err)
	}
	principal.Username = "not-an-identity"
	if _, err := statsScope(principal); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("invalid guest scope error = %v", err)
	}
}
