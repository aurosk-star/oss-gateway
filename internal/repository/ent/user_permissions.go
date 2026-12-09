package ent

import (
	"context"

	generated "oneimg/ent"
	"oneimg/ent/session"
	"oneimg/ent/user"
	"oneimg/internal/domain"
)

func (r *userRepository) UpdateUserPermissions(ctx context.Context, id int, buckets []int, codes []string) error {
	return withinAuthTransaction(ctx, r.client, func(client *generated.Client) error {
		update := client.User.UpdateOneID(id).AddAuthVersion(1)
		if buckets != nil {
			update.SetBucketPermissions(buckets)
		}
		if codes != nil {
			update.SetPermissionCodes(codes)
		}
		if err := update.Exec(ctx); err != nil {
			return mapEntError(err)
		}
		_, err := client.Session.Delete().Where(session.HasUserWith(user.IDEQ(id))).Exec(ctx)
		return mapEntError(err)
	})
}

func (r *userRepository) ResetUserPassword(ctx context.Context, id int, hash string, allowAdmin bool) error {
	return withinAuthTransaction(ctx, r.client, func(client *generated.Client) error {
		update := client.User.UpdateOneID(id).SetPasswordHash(hash).AddAuthVersion(1)
		if !allowAdmin {
			update.Where(user.RoleNEQ(domain.RoleAdmin))
		}
		if err := update.Exec(ctx); err != nil {
			return mapProtectedUserUpdate(ctx, client, id, allowAdmin, "不能重置管理员密码", err)
		}
		return revokeUserCredentials(ctx, client, id)
	})
}

func (r *userRepository) UpdateUserQuota(ctx context.Context, id int, quota *int64, allowAdmin bool) error {
	update := r.client.User.UpdateOneID(id)
	if !allowAdmin {
		update.Where(user.RoleNEQ(domain.RoleAdmin))
	}
	if quota == nil {
		update.ClearQuotaBytes()
	} else {
		update.SetQuotaBytes(*quota)
	}
	return mapProtectedUserUpdate(ctx, r.client, id, allowAdmin, "不能修改管理员的配额", update.Exec(ctx))
}

func mapProtectedUserUpdate(ctx context.Context, client *generated.Client, id int, allowAdmin bool, message string, err error) error {
	if allowAdmin || !generated.IsNotFound(err) {
		return mapEntError(err)
	}
	exists, lookupErr := client.User.Query().Where(user.IDEQ(id)).Exist(ctx)
	if lookupErr != nil {
		return mapEntError(lookupErr)
	}
	if exists {
		return domain.Wrap(domain.KindForbidden, message, nil)
	}
	return mapEntError(err)
}
