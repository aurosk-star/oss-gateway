package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"oneimg/internal/domain"
)

func TestSystemVersionUsesCachedReleaseAndChecksPermissions(t *testing.T) {
	version := &OperationsService{}
	version.release.info = &SystemRelease{TagName: "v3.6.0"}
	version.release.expires = time.Now().Add(time.Minute)
	admin := domain.Principal{UserID: 1, Role: domain.RoleAdmin}
	result, err := version.SystemVersion(t.Context(), admin, false)
	if err != nil || result.Repository == "" || result.Current == "" || result.Latest != nil {
		t.Fatalf("version without update check = %#v, %v", result, err)
	}
	result, err = version.SystemVersion(t.Context(), admin, true)
	if err != nil || result.Latest == nil || result.Latest.TagName != "v3.6.0" || result.UpdateAvailable == nil {
		t.Fatalf("version with cached update check = %#v, %v", result, err)
	}
	owner := domain.Principal{UserID: 2, Role: domain.RoleUser}
	if _, err := version.SystemVersion(context.Background(), owner, false); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("ordinary user version check = %v", err)
	}
}

func TestDecodeSystemReleaseBoundsAndValidatesLink(t *testing.T) {
	result, err := decodeSystemRelease(strings.NewReader(`{"tag_name":" v3.6.0 ","html_url":"https://github.com/aurosk-star/oss-gateway/releases/tag/v3.6.0"}`))
	if err != nil || result.TagName != "v3.6.0" || result.HTMLURL == "" {
		t.Fatalf("valid release = %#v, %v", result, err)
	}
	result, err = decodeSystemRelease(strings.NewReader(`{"tag_name":"v3.6.0","html_url":"https://example.org/releases/tag/v3.6.0"}`))
	if err != nil || result.HTMLURL != "" {
		t.Fatalf("unexpected release link = %#v, %v", result, err)
	}
	if _, err := decodeSystemRelease(strings.NewReader(strings.Repeat(" ", 256<<10+1))); err == nil {
		t.Fatal("oversized response accepted")
	}
}

func TestNewerVersion(t *testing.T) {
	for _, tc := range []struct {
		current, latest string
		want            bool
	}{
		{"v3.5.8", "3.5.10", true},
		{"3.6", "3.5.10", false},
		{"3.5", "3.5.0", false},
		{"dev", "v3.5.8", false},
		{"3.5.8-rc1", "v3.5.8", false},
		{"3.5.8", "3.18446744073709551616.0", false},
	} {
		if got := newerVersion(tc.current, tc.latest); got != tc.want {
			t.Errorf("newerVersion(%q, %q) = %v, want %v", tc.current, tc.latest, got, tc.want)
		}
	}
}
