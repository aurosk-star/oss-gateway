package service

import (
	"context"
	"slices"

	"oneimg/internal/domain"
)

type storagePolicyReader interface {
	List(context.Context) ([]domain.StorageBucket, error)
	RolePolicies(context.Context) ([]domain.RoleStoragePolicy, error)
}

func storagePolicySnapshot(ctx context.Context, reader storagePolicyReader) ([]domain.StorageBucket, map[int]domain.RoleStoragePolicy, error) {
	policies := map[int]domain.RoleStoragePolicy{}
	if reader == nil {
		return nil, policies, nil
	}
	buckets, err := reader.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	rows, err := reader.RolePolicies(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, row := range rows {
		policies[row.Role] = row
	}
	return buckets, policies, nil
}

func policyBucketSummaries(buckets []domain.StorageBucket) []domain.AccessPolicyBucket {
	result := make([]domain.AccessPolicyBucket, 0, len(buckets))
	for _, bucket := range buckets {
		result = append(result, domain.AccessPolicyBucket{ID: bucket.ID, Name: bucket.Name, Type: bucket.Type, Disabled: bucket.Disabled, Capacity: uint64(bucket.Capacity), Usage: uint64(bucket.Usage)})
	}
	return result
}

func policyInheritedIDs(role int, settings domain.AuthSettings, policy domain.RoleStoragePolicy, buckets []domain.StorageBucket) []int {
	available := domain.SelectStoragePool(role, nil, settings, policy, buckets)
	ids := make([]int, 0, len(available))
	for _, bucket := range available {
		ids = append(ids, bucket.ID)
	}
	slices.Sort(ids)
	return ids
}

func policyRoleSummaries(settings domain.AuthSettings, buckets []domain.StorageBucket, policies map[int]domain.RoleStoragePolicy) []domain.RoleStorageAssignment {
	result := make([]domain.RoleStorageAssignment, 0, 3)
	for _, role := range []int{domain.RoleAdmin, domain.RoleUser, domain.RoleGuest} {
		policy := policies[role]
		summary := domain.RoleStorageAssignment{Role: role, Mode: domain.RoleStorageLegacy, BucketIDs: []int{}, EffectiveBucketIDs: policyInheritedIDs(role, settings, policy, buckets)}
		if policy.Mode == string(domain.RoleStorageCustom) {
			summary.Mode = domain.RoleStorageCustom
			summary.BucketIDs = append(summary.BucketIDs, policy.BucketIDs...)
		}
		result = append(result, summary)
	}
	return result
}
