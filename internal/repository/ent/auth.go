package ent

import (
	"context"
	"log/slog"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	generated "oneimg/ent"
	"oneimg/ent/authsetting"
	"oneimg/ent/externalidentity"
	"oneimg/ent/image"
	"oneimg/ent/privatefile"
	"oneimg/ent/s3bucket"
	"oneimg/ent/s3credential"
	"oneimg/ent/s3multipartupload"
	"oneimg/ent/s3object"
	"oneimg/ent/session"
	"oneimg/ent/user"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type userRepository struct{ client *generated.Client }
type sessionRepository struct {
	client        *generated.Client
	inTransaction bool
}

func NewUserRepository(client *generated.Client) repository.UserManagementRepository {
	return &userRepository{client: client}
}

func NewSessionRepository(client *generated.Client) *sessionRepository {
	return &sessionRepository{client: client}
}

func (r *sessionRepository) SessionEpoch(ctx context.Context) (int, error) {
	value, err := r.client.AuthSetting.Get(ctx, 1)
	if generated.IsNotFound(err) {
		if _, err := NewAuthSettingsRepository(r.client).Get(ctx); err != nil {
			return 0, err
		}
		value, err = r.client.AuthSetting.Get(ctx, 1)
	}
	if err != nil {
		return 0, mapEntError(err)
	}
	return value.SessionEpoch, nil
}

func (r *userRepository) Count(ctx context.Context) (int, error) {
	return r.client.User.Query().Count(ctx)
}

func (r *userRepository) Create(ctx context.Context, params repository.CreateUserParams) (domain.User, error) {
	created, err := r.client.User.Create().
		SetUsername(params.Username).
		SetPasswordHash(params.PasswordHash).
		SetRole(params.Role).
		SetBucketPermissions([]int{}).
		Save(ctx)
	if err != nil {
		return domain.User{}, mapEntError(err)
	}
	return mapUser(created), nil
}

func (r *userRepository) FindByUsername(ctx context.Context, username string) (domain.User, error) {
	found, err := r.client.User.Query().Where(user.UsernameEQ(username)).Only(ctx)
	if err != nil {
		return domain.User{}, mapEntError(err)
	}
	return mapUser(found), nil
}

func (r *userRepository) UsernameExistsFold(ctx context.Context, username string) (bool, error) {
	exists, err := r.client.User.Query().Where(user.UsernameEqualFold(username)).Exist(ctx)
	if err != nil {
		return false, mapEntError(err)
	}
	return exists, nil
}

func (r *userRepository) FindByID(ctx context.Context, id int) (domain.User, error) {
	found, err := r.client.User.Get(ctx, id)
	if err != nil {
		return domain.User{}, mapEntError(err)
	}
	return mapUser(found), nil
}

func (r *userRepository) List(ctx context.Context, filter repository.UserListFilter) (repository.UserPage, error) {
	query := r.client.User.Query()
	if filter.ID > 0 {
		query.Where(user.IDEQ(filter.ID))
	}
	if filter.Username != "" {
		query.Where(user.UsernameContainsFold(filter.Username))
	}
	if filter.Role > 0 {
		query.Where(user.RoleEQ(filter.Role))
	}
	total, err := query.Clone().Count(ctx)
	if err != nil {
		return repository.UserPage{}, mapEntError(err)
	}
	values, err := query.
		Order(user.ByID(entsql.OrderDesc())).
		Offset((filter.Page - 1) * filter.Limit).
		Limit(filter.Limit).
		All(ctx)
	if err != nil {
		return repository.UserPage{}, mapEntError(err)
	}
	users := make([]domain.User, 0, len(values))
	for _, value := range values {
		users = append(users, mapUser(value))
	}
	page := repository.UserPage{Total: total, Users: users}
	if len(values) == 0 {
		return page, nil
	}
	ids := make([]int, 0, len(values))
	for _, value := range values {
		ids = append(ids, value.ID)
	}
	var sums []struct {
		UserID int   `json:"user_id"`
		Sum    int64 `json:"sum"`
	}
	err = r.client.Image.Query().Where(image.UserIDIn(ids...), image.DeletingEQ(false)).
		GroupBy(image.FieldUserID).Aggregate(generated.Sum(image.FieldFileSize)).Scan(ctx, &sums)
	if err != nil {
		slog.Warn("read user image usage", "error", err)
		return page, nil
	}
	page.UsageByUserID = make(map[int]int64, len(values))
	for _, id := range ids {
		page.UsageByUserID[id] = 0
	}
	for _, row := range sums {
		page.UsageByUserID[row.UserID] = row.Sum
	}
	sums = nil
	err = r.client.PrivateFile.Query().Where(privatefile.UserIDIn(ids...), privatefile.StatusEQ(privatefile.StatusReady)).
		GroupBy(privatefile.FieldUserID).Aggregate(generated.Sum(privatefile.FieldFileSize)).Scan(ctx, &sums)
	if err != nil {
		slog.Warn("read user file usage", "error", err)
		return page, nil
	}
	for _, row := range sums {
		page.UsageByUserID[row.UserID] += row.Sum
	}
	return page, nil
}

func (r *userRepository) Delete(ctx context.Context, id int) error {
	return withinAuthTransaction(ctx, r.client, func(client *generated.Client) error {
		if _, err := client.ExternalIdentity.Update().
			Where(externalidentity.HasUserWith(user.IDEQ(id))).
			SetDisabled(true).ClearUser().Save(ctx); err != nil {
			return mapEntError(err)
		}
		if _, err := client.User.UpdateOneID(id).AddAuthVersion(1).Save(ctx); err != nil {
			return mapEntError(err)
		}
		if err := revokeUserCredentials(ctx, client, id); err != nil {
			return err
		}
		buckets, err := client.S3Bucket.Query().Where(s3bucket.OwnerIDEQ(id)).IDs(ctx)
		if err != nil {
			return mapEntError(err)
		}
		if len(buckets) > 0 {
			if _, err := client.S3Object.Delete().Where(s3object.S3BucketIDIn(buckets...)).Exec(ctx); err != nil {
				return mapEntError(err)
			}
			if err := deleteMultipartUploads(ctx, client, s3multipartupload.OwnerIDEQ(id)); err != nil {
				return err
			}
			if _, err := client.S3Credential.Delete().Where(s3credential.OwnerIDEQ(id)).Exec(ctx); err != nil {
				return mapEntError(err)
			}
			if _, err := client.S3Bucket.Delete().Where(s3bucket.IDIn(buckets...)).Exec(ctx); err != nil {
				return mapEntError(err)
			}
		}
		if _, err := client.PrivateFile.Update().Where(privatefile.UserIDEQ(id), privatefile.StatusEQ(privatefile.StatusReady)).
			SetStatus(privatefile.StatusDeleting).SetCleanupAfter(time.Now()).Save(ctx); err != nil {
			return mapEntError(err)
		}
		return mapEntError(client.User.DeleteOneID(id).Exec(ctx))
	})
}

func (r *userRepository) UpdateRole(ctx context.Context, id, role int) error {
	return withinAuthTransaction(ctx, r.client, func(client *generated.Client) error {
		if _, err := client.User.UpdateOneID(id).SetRole(role).AddAuthVersion(1).Save(ctx); err != nil {
			return mapEntError(err)
		}
		return deleteUserSessions(ctx, client, id)
	})
}

func (r *userRepository) UpdatePassword(ctx context.Context, id int, hash string) error {
	return withinAuthTransaction(ctx, r.client, func(client *generated.Client) error {
		if _, err := client.User.UpdateOneID(id).SetPasswordHash(hash).AddAuthVersion(1).Save(ctx); err != nil {
			return mapEntError(err)
		}
		if err := revokeLegacyUserCredential(ctx, client, id); err != nil {
			return err
		}
		return revokeUserCredentials(ctx, client, id)
	})
}

func (r *userRepository) UpdateBucketPermissions(ctx context.Context, id int, permissions []int) error {
	_, err := r.client.User.UpdateOneID(id).SetBucketPermissions(permissions).Save(ctx)
	return mapEntError(err)
}

func (r *sessionRepository) Create(ctx context.Context, params repository.CreateSessionParams) error {
	_, hasEpoch := repository.SessionEpochFromContext(ctx)
	if (params.ExpectedAuthVersion == nil && !hasEpoch) || r.inTransaction {
		return createSession(ctx, r.client, params)
	}
	return withinAuthTransaction(ctx, r.client, func(client *generated.Client) error {
		return createSession(ctx, client, params)
	})
}

func createSession(ctx context.Context, client *generated.Client, params repository.CreateSessionParams) error {
	if params.ExpectedAuthVersion != nil {
		// The lock serializes session creation with account revocation.
		_, err := client.User.Query().Unique(false).Where(
			user.IDEQ(params.Principal.UserID), user.AuthVersionEQ(*params.ExpectedAuthVersion), lockForShare,
		).Only(ctx)
		if generated.IsNotFound(err) {
			return sessionRevoked()
		}
		if err != nil {
			return mapEntError(err)
		}
	}
	if epoch, ok := repository.SessionEpochFromContext(ctx); ok {
		value, err := client.AuthSetting.Query().Unique(false).Where(authsetting.IDEQ(1), lockForShare).Only(ctx)
		if err != nil {
			return mapEntError(err)
		}
		if value.SessionEpoch != epoch {
			return sessionRevoked()
		}
	}
	creator := client.Session.Create().
		SetTokenHash(params.TokenHash).
		SetPrincipalID(params.Principal.UserID).
		SetPrincipalUsername(params.Principal.Username).
		SetPrincipalRole(params.Principal.Role).
		SetExpiresAt(params.ExpiresAt).
		SetNillableUserID(nil)
	if params.Principal.Role != domain.RoleGuest && params.Principal.UserID > 0 {
		creator.SetUserID(params.Principal.UserID)
	}
	_, err := creator.Save(ctx)
	return mapEntError(err)
}

func (r *sessionRepository) FindActiveByTokenHash(ctx context.Context, tokenHash string, now time.Time) (domain.Principal, error) {
	found, err := r.client.Session.Query().
		Where(session.TokenHashEQ(tokenHash), session.ExpiresAtGT(now)).
		WithUser().
		Only(ctx)
	if err != nil {
		return domain.Principal{}, mapEntError(err)
	}
	principal := domain.Principal{UserID: found.PrincipalID, Username: found.PrincipalUsername, Role: found.PrincipalRole}
	if principal.Role != domain.RoleGuest && found.Edges.User == nil {
		return domain.Principal{}, domain.Wrap(domain.KindInternal, "session user is missing", nil)
	}
	if found.Edges.User != nil {
		principal = domain.Principal{UserID: found.Edges.User.ID, Username: found.Edges.User.Username, Role: found.Edges.User.Role, PermissionCodes: found.Edges.User.PermissionCodes}
	}
	return principal, nil
}

func (r *sessionRepository) DeleteByTokenHash(ctx context.Context, tokenHash string) error {
	_, err := r.client.Session.Delete().Where(session.TokenHashEQ(tokenHash)).Exec(ctx)
	return mapEntError(err)
}

func mapUser(value *generated.User) domain.User {
	return domain.User{
		ID:                value.ID,
		Username:          value.Username,
		PasswordHash:      value.PasswordHash,
		AuthVersion:       value.AuthVersion,
		Role:              value.Role,
		BucketPermissions: value.BucketPermissions,
		PermissionCodes:   value.PermissionCodes,
		QuotaBytes:        value.QuotaBytes,
		CreatedAt:         value.CreatedAt,
		UpdatedAt:         value.UpdatedAt,
	}
}

func mapEntError(err error) error {
	if err == nil {
		return nil
	}
	if generated.IsNotFound(err) {
		return domain.Wrap(domain.KindNotFound, "record not found", err)
	}
	if generated.IsConstraintError(err) {
		return domain.Wrap(domain.KindConflict, "record conflicts with existing data", err)
	}
	return domain.Wrap(domain.KindInternal, "repository operation failed", err)
}
