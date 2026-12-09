package domain

type RoleStorageMode string

const (
	// Legacy inherits the site defaults. Custom uses the listed bucket pool,
	// including an explicitly empty pool.
	RoleStorageLegacy RoleStorageMode = "legacy"
	RoleStorageCustom RoleStorageMode = "custom"
)

type RoleStorageAssignment struct {
	Role               int             `json:"role"`
	Mode               RoleStorageMode `json:"mode"`
	BucketIDs          []int           `json:"bucket_ids"`
	EffectiveBucketIDs []int           `json:"effective_bucket_ids"`
}

type AccessPolicyBucket struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Disabled bool   `json:"disabled"`
	Capacity uint64 `json:"capacity"`
	Usage    uint64 `json:"usage"`
}

type AccessPolicy struct {
	MultiStorageSync        bool                    `json:"multi_storage_sync"`
	GuestEnabled            bool                    `json:"guest_enabled"`
	GuestStorageID          int                     `json:"guest_storage_id"`
	EffectiveGuestStorageID int                     `json:"effective_guest_storage_id"`
	DefaultStorageID        int                     `json:"default_storage_id"`
	Buckets                 []AccessPolicyBucket    `json:"buckets"`
	Roles                   []RoleStorageAssignment `json:"roles"`
	CanEditGuestStorage     bool                    `json:"can_edit_guest_storage"`
	CanAssignUsers          bool                    `json:"can_assign_users"`
}

type UserAccessSummary struct {
	StorageMode               string `json:"storage_mode"`
	StorageCount              int    `json:"storage_count"`
	DefaultStorageID          int    `json:"default_storage_id"`
	DefaultStorageIncluded    bool   `json:"default_storage_included"`
	LocalStorageIncluded      bool   `json:"local_storage_included"`
	AllManagementPermissions  bool   `json:"all_management_permissions"`
	AdditionalPermissionCount int    `json:"additional_permission_count"`
	InheritedBucketIDs        []int  `json:"inherited_bucket_ids"`
}

type UserQuotaSummary struct {
	QuotaBytes  int64   `json:"quota_bytes"`
	UsedBytes   *int64  `json:"used_bytes"`
	QuotaCustom bool    `json:"quota_custom"`
	Unlimited   bool    `json:"unlimited"`
	Percent     float64 `json:"percent"`
	AdminExempt bool    `json:"admin_exempt,omitempty"`
}

func (s AuthSettings) EffectiveGuestStorageID() int {
	if s.GuestStorageID > 0 {
		return s.GuestStorageID
	}
	return s.DefaultStorageID
}

// EffectiveQuotaBytes resolves a missing override to the site default. Zero
// represents an explicit unlimited quota at either level.
func EffectiveQuotaBytes(override *int64, defaultQuota int64) int64 {
	if override != nil {
		return *override
	}
	return defaultQuota
}
