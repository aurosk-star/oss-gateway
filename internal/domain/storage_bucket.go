package domain

import (
	"slices"
	"time"
)

type StorageBucket struct {
	ID               int
	Name             string
	Type             string
	Disabled         bool
	Capacity         int64
	Usage            int64
	Reserved         int64
	PublicBaseURL    string
	ConfigCiphertext string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

type RoleStoragePolicy struct {
	Role      int
	Mode      string
	BucketIDs []int
	UpdatedAt time.Time
}

func DefaultUploadStorageID(role int, settings AuthSettings) int {
	if role == RoleGuest {
		return settings.EffectiveGuestStorageID()
	}
	return settings.DefaultStorageID
}

// StoragePoolAllows checks bucket access independently of its available capacity.
func StoragePoolAllows(role int, grants []int, settings AuthSettings, policy RoleStoragePolicy, bucket StorageBucket, direct bool) bool {
	if bucket.Disabled {
		return false
	}
	if direct && policy.Mode != string(RoleStorageCustom) {
		return role != RoleGuest && (role == RoleAdmin || bucket.ID == settings.DefaultStorageID || slices.Contains(grants, bucket.ID))
	}
	if settings.MultiStorageSync && bucket.Type == "default" {
		return false
	}
	if policy.Mode == string(RoleStorageCustom) {
		if slices.Contains(policy.BucketIDs, bucket.ID) {
			return true
		}
		return role != RoleGuest && (settings.MultiStorageSync || role != RoleAdmin) && slices.Contains(grants, bucket.ID)
	}
	if role == RoleGuest {
		return bucket.ID == settings.EffectiveGuestStorageID()
	}
	if settings.MultiStorageSync {
		return slices.Contains(grants, bucket.ID)
	}
	return role == RoleAdmin || bucket.ID == settings.DefaultStorageID || slices.Contains(grants, bucket.ID)
}

func SelectStoragePool(role int, grants []int, settings AuthSettings, policy RoleStoragePolicy, buckets []StorageBucket) []StorageBucket {
	selected := make([]StorageBucket, 0, len(buckets))
	seen := make(map[int]bool, len(buckets))
	for _, bucket := range buckets {
		if seen[bucket.ID] || !StoragePoolAllows(role, grants, settings, policy, bucket, false) {
			continue
		}
		full := bucket.Capacity > 0 && (bucket.Usage >= bucket.Capacity || bucket.Reserved >= bucket.Capacity-bucket.Usage)
		if full && (policy.Mode == string(RoleStorageCustom) || (!settings.MultiStorageSync && bucket.ID != DefaultUploadStorageID(role, settings))) {
			continue
		}
		selected = append(selected, bucket)
		seen[bucket.ID] = true
	}
	return selected
}
