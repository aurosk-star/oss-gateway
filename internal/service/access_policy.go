package service

import (
	"context"
	"slices"

	"oneimg/internal/repository"

	"oneimg/internal/domain"
)

type UserQuotaResult struct {
	UserID         int    `json:"user_id"`
	QuotaBytes     *int64 `json:"quota_bytes"`
	EffectiveQuota int64  `json:"effective_quota"`
	UsedBytes      *int64 `json:"used_bytes"`
}

func (s *userManagementService) UpdateQuota(ctx context.Context, actor domain.Principal, targetID int, quota *int64) (UserQuotaResult, error) {
	if !actor.CanManageSettings() {
		return UserQuotaResult{}, domain.Wrap(domain.KindForbidden, "无操作权限，需要任一系统设置权限", nil)
	}
	if targetID < 1 {
		return UserQuotaResult{}, domain.Wrap(domain.KindValidation, "用户ID参数错误", nil)
	}
	if targetID == domain.SuperAdminID {
		return UserQuotaResult{}, domain.Wrap(domain.KindValidation, "超级管理员不受配额限制，无需设置", nil)
	}
	if quota != nil && *quota < 0 {
		return UserQuotaResult{}, domain.Wrap(domain.KindValidation, "配额不能为负数", nil)
	}
	if quota != nil && *quota > 1<<50 {
		return UserQuotaResult{}, domain.Wrap(domain.KindValidation, "配额超出允许范围（最大 1 PiB，不限请填 0）", nil)
	}
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return UserQuotaResult{}, err
	}
	if err := s.users.UpdateUserQuota(ctx, targetID, quota, actor.IsSuperAdmin()); err != nil {
		return UserQuotaResult{}, err
	}
	return UserQuotaResult{
		UserID:         targetID,
		QuotaBytes:     quota,
		EffectiveQuota: domain.EffectiveQuotaBytes(quota, settings.DefaultUserQuota),
	}, nil
}

func (s *userManagementService) AccessPolicy(ctx context.Context, actor domain.Principal) (domain.AccessPolicy, error) {
	if err := requireAdmin(actor); err != nil {
		return domain.AccessPolicy{}, err
	}
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return domain.AccessPolicy{}, err
	}
	buckets, policies, err := storagePolicySnapshot(ctx, s.storage)
	if err != nil {
		return domain.AccessPolicy{}, err
	}
	roles := policyRoleSummaries(settings, buckets, policies)
	guestID := settings.EffectiveGuestStorageID()
	for _, role := range roles {
		if role.Role != domain.RoleGuest || role.Mode != domain.RoleStorageCustom {
			continue
		}
		guestID = 0
		if len(role.EffectiveBucketIDs) == 1 {
			guestID = role.EffectiveBucketIDs[0]
		}
		break
	}
	return domain.AccessPolicy{
		MultiStorageSync:        settings.MultiStorageSync,
		GuestEnabled:            settings.Tourist,
		GuestStorageID:          settings.GuestStorageID,
		EffectiveGuestStorageID: guestID,
		DefaultStorageID:        settings.DefaultStorageID,
		Buckets:                 policyBucketSummaries(buckets),
		Roles:                   roles,
		CanEditGuestStorage:     canEditStoragePolicy(actor),
		CanAssignUsers:          actor.CanManagePermission(domain.PermissionUserUpdate),
	}, nil
}

func (s *userManagementService) summarizeUserPage(ctx context.Context, actor domain.Principal, page repository.UserPage) (repository.UserPage, error) {
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return repository.UserPage{}, err
	}
	buckets, policies, err := storagePolicySnapshot(ctx, s.storage)
	if err != nil {
		return repository.UserPage{}, err
	}
	page.MultiStorageSync = settings.MultiStorageSync
	page.DefaultUserQuota = settings.DefaultUserQuota
	page.CanManageQuota = actor.CanManageSettings()
	page.AccessByUserID = make(map[int]domain.UserAccessSummary, len(page.Users))
	page.QuotaByUserID = make(map[int]domain.UserQuotaSummary, len(page.Users))
	for _, user := range page.Users {
		page.AccessByUserID[user.ID] = summarizeUserStorage(user, settings, policies[user.Role], buckets)
		var usedBytes *int64
		if used, ok := page.UsageByUserID[user.ID]; ok {
			usedBytes = &used
		}
		page.QuotaByUserID[user.ID] = summarizeUserQuota(user, settings.DefaultUserQuota, usedBytes)
	}
	return page, nil
}

func summarizeUserStorage(user domain.User, settings domain.AuthSettings, policy domain.RoleStoragePolicy, buckets []domain.StorageBucket) domain.UserAccessSummary {
	available := domain.SelectStoragePool(user.Role, user.BucketPermissions, settings, policy, buckets)
	summary := domain.UserAccessSummary{
		StorageMode:              "single",
		StorageCount:             len(available),
		DefaultStorageID:         domain.DefaultUploadStorageID(user.Role, settings),
		AllManagementPermissions: user.ID == domain.SuperAdminID || slices.Contains(user.PermissionCodes, "*"),
		InheritedBucketIDs:       policyInheritedIDs(user.Role, settings, policy, buckets),
	}
	uniquePermissions := map[string]bool{}
	for _, code := range user.PermissionCodes {
		if _, ok := domain.PermissionName(code); ok {
			uniquePermissions[code] = true
		}
	}
	summary.AdditionalPermissionCount = len(uniquePermissions)
	if settings.MultiStorageSync {
		summary.StorageMode = "multi"
		summary.LocalStorageIncluded = slices.ContainsFunc(buckets, func(bucket domain.StorageBucket) bool { return bucket.Type == "default" })
	} else {
		summary.DefaultStorageIncluded = slices.ContainsFunc(available, func(bucket domain.StorageBucket) bool { return bucket.ID == summary.DefaultStorageID })
	}
	return summary
}

func summarizeUserQuota(user domain.User, defaultQuota int64, used *int64) domain.UserQuotaSummary {
	if user.Role == domain.RoleAdmin || user.ID == domain.SuperAdminID {
		return domain.UserQuotaSummary{UsedBytes: used, Unlimited: true, AdminExempt: true}
	}
	quota := domain.EffectiveQuotaBytes(user.QuotaBytes, defaultQuota)
	summary := domain.UserQuotaSummary{QuotaBytes: quota, UsedBytes: used, QuotaCustom: user.QuotaBytes != nil, Unlimited: quota <= 0}
	if used != nil && quota > 0 {
		summary.Percent = min(100, float64(*used)/float64(quota)*100)
	}
	return summary
}
