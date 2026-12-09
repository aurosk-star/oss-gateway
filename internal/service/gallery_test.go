package service

import (
	"strings"
	"testing"

	"oneimg/internal/domain"
)

func TestGalleryImageAccess(t *testing.T) {
	guestKey := strings.Join([]string{"00000000", "0000", "4000", "8000", "000000000001"}, "-")
	cases := []struct {
		name       string
		actor      domain.Principal
		ownerID    int
		ownerUUID  string
		permission string
		want       bool
	}{
		{name: "admin can see own image", actor: domain.Principal{UserID: 3, Role: domain.RoleAdmin}, ownerID: 3, want: true},
		{name: "admin detail access is owner-only", actor: domain.Principal{UserID: 3, Role: domain.RoleAdmin}, ownerID: 2},
		{name: "delegated admin can tag another user", actor: domain.Principal{UserID: 3, Role: domain.RoleAdmin, PermissionCodes: []string{"image:tag:add"}}, ownerID: 2, permission: "image:tag:add", want: true},
		{name: "delegated admin cannot tag superadmin image", actor: domain.Principal{UserID: 3, Role: domain.RoleAdmin, PermissionCodes: []string{"*"}}, ownerID: 1, permission: "image:tag:add"},
		{name: "superadmin API token cannot read another user", actor: domain.Principal{UserID: 1, Role: domain.RoleUser, APIToken: true}, ownerID: 2},
		{name: "superadmin API token can read its own image", actor: domain.Principal{UserID: 1, Role: domain.RoleUser, APIToken: true}, ownerID: 1, want: true},
		{name: "guest matches persisted identity", actor: domain.Principal{UserID: -1, Role: domain.RoleGuest, Username: guestKey}, ownerID: -1, ownerUUID: guestKey, want: true},
		{name: "guest identity needs matching UUID", actor: domain.Principal{UserID: -1, Role: domain.RoleGuest, Username: guestKey}, ownerID: -1, ownerUUID: "different"},
		{name: "guest cannot take signed-in fast path", actor: domain.Principal{UserID: 1, Role: domain.RoleGuest, Username: guestKey}, ownerID: 1, ownerUUID: guestKey},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CanAccessGalleryImage(tc.actor, tc.ownerID, tc.ownerUUID, tc.permission); got != tc.want {
				t.Fatalf("CanAccessGalleryImage = %v, want %v", got, tc.want)
			}
		})
	}
}
