package ent

import (
	"context"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	generated "oneimg/ent"
	"oneimg/ent/fileshare"
	"oneimg/ent/predicate"
	"oneimg/ent/privatefile"
	"oneimg/ent/user"
	"oneimg/internal/domain"
)

func ownedPrivateFile(userID, id int) []predicate.PrivateFile {
	return []predicate.PrivateFile{
		privatefile.IDEQ(id), privatefile.UserIDEQ(userID), privatefile.StatusEQ(privatefile.StatusReady),
	}
}

func (r *privateFiles) ListShares(ctx context.Context, userID, fileID int, now time.Time) ([]domain.FileShare, error) {
	if _, err := r.Owned(ctx, userID, fileID); err != nil {
		return nil, err
	}
	rows, err := r.client.FileShare.Query().Where(fileshare.HasFileWith(ownedPrivateFile(userID, fileID)...),
		fileshare.ExpiresAtGT(now)).Order(generated.Desc(fileshare.FieldID)).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	result := make([]domain.FileShare, 0, len(rows))
	for _, row := range rows {
		result = append(result, mapFileShare(row))
	}
	return result, nil
}

func (r *privateFiles) CreateShare(ctx context.Context, userID, fileID int, hash string, now, expires time.Time) (domain.FileShare, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.FileShare{}, mapEntError(err)
	}
	defer tx.Rollback()
	if _, err := tx.PrivateFile.Query().Where(ownedPrivateFile(userID, fileID)...).ForUpdate().Only(ctx); err != nil {
		return domain.FileShare{}, mapEntError(err)
	}
	count, err := tx.FileShare.Query().Where(fileshare.FileIDEQ(fileID), fileshare.ExpiresAtGT(now)).Count(ctx)
	if err != nil {
		return domain.FileShare{}, mapEntError(err)
	}
	if count >= 100 {
		return domain.FileShare{}, domain.Wrap(domain.KindConflict, "该文件已有 100 个有效分享链接，请先撤销已有链接", nil)
	}
	row, err := tx.FileShare.Create().SetFileID(fileID).SetTokenHash(hash).SetCreatedAt(now).SetExpiresAt(expires).Save(ctx)
	if err != nil {
		return domain.FileShare{}, mapEntError(err)
	}
	return mapFileShare(row), mapEntError(tx.Commit())
}

func (r *privateFiles) RevokeShare(ctx context.Context, userID, fileID, shareID int) error {
	count, err := r.client.FileShare.Delete().
		Where(fileshare.IDEQ(shareID), fileshare.HasFileWith(ownedPrivateFile(userID, fileID)...)).Exec(ctx)
	if err == nil && count == 0 {
		return domain.Wrap(domain.KindNotFound, "分享链接不存在", nil)
	}
	return mapEntError(err)
}

func (r *privateFiles) SharedFile(ctx context.Context, hash string, now time.Time) (domain.PrivateFile, error) {
	file, err := r.client.PrivateFile.Query().Where(privatefile.StatusEQ(privatefile.StatusReady),
		privatefile.HasSharesWith(fileshare.TokenHashEQ(hash), fileshare.ExpiresAtGT(now)),
		func(selector *entsql.Selector) {
			owner := entsql.Table(user.Table)
			query := entsql.Select(owner.C(user.FieldID)).From(owner).Where(entsql.ColumnsEQ(
				owner.C(user.FieldID), selector.C(privatefile.FieldUserID),
			))
			selector.Where(entsql.Exists(query))
		}).Only(ctx)
	return mapPrivateFile(file), mapEntError(err)
}

func (r *privateFiles) DeleteExpiredShares(ctx context.Context, now time.Time) error {
	_, err := r.client.FileShare.Delete().Where(fileshare.ExpiresAtLTE(now)).Exec(ctx)
	return mapEntError(err)
}

func mapFileShare(row *generated.FileShare) domain.FileShare {
	return domain.FileShare{ID: row.ID, CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt}
}
