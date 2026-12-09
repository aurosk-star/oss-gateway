package domain

import "testing"

func TestStoragePoolAccess(t *testing.T) {
	settings := AuthSettings{DefaultStorageID: 2, GuestStorageID: 3, MultiStorageSync: true}
	local := StorageBucket{ID: 1, Type: "default"}
	remote := StorageBucket{ID: 2, Type: "r2"}
	empty := RoleStoragePolicy{Mode: "custom"}
	if StoragePoolAllows(RoleUser, nil, settings, RoleStoragePolicy{}, remote, false) {
		t.Fatal("legacy sync unexpectedly inherited the remote default")
	}
	if !StoragePoolAllows(RoleUser, nil, settings, RoleStoragePolicy{}, remote, true) {
		t.Fatal("legacy direct upload lost its default bucket")
	}
	if StoragePoolAllows(RoleUser, nil, settings, empty, remote, true) {
		t.Fatal("explicit empty role pool inherited the default")
	}
	if !StoragePoolAllows(RoleUser, []int{2}, settings, empty, remote, true) {
		t.Fatal("explicit account grant was lost")
	}
	if StoragePoolAllows(RoleUser, []int{1}, settings, empty, local, false) {
		t.Fatal("built-in local bucket was offered as a sync destination")
	}
	remote.Disabled = true
	if StoragePoolAllows(RoleAdmin, []int{2}, settings, empty, remote, true) {
		t.Fatal("disabled bucket was authorized")
	}
}
