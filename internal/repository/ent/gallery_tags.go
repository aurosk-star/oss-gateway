package ent

import (
	"context"

	generated "oneimg/ent"
	"oneimg/ent/image"
	"oneimg/ent/tag"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

func (r *galleryRepository) ListTags(ctx context.Context) ([]repository.GalleryTag, error) {
	tags, err := r.client.Tag.Query().Order(generated.Asc(tag.FieldID)).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	result := make([]repository.GalleryTag, 0, len(tags))
	for _, row := range tags {
		result = append(result, repository.GalleryTag{ID: row.ID, Name: row.Name})
	}
	return result, nil
}

func (r *galleryRepository) WriteTag(ctx context.Context, id int, name string) (repository.GalleryTag, error) {
	var row *generated.Tag
	var err error
	if id == 0 {
		row, err = r.client.Tag.Create().SetName(name).Save(ctx)
	} else {
		row, err = r.client.Tag.UpdateOneID(id).SetName(name).Save(ctx)
	}
	if generated.IsConstraintError(err) {
		return repository.GalleryTag{}, domain.Wrap(domain.KindConflict, "标签已存在", err)
	}
	if err != nil {
		return repository.GalleryTag{}, mapEntError(err)
	}
	return repository.GalleryTag{ID: row.ID, Name: row.Name}, nil
}

func (r *galleryRepository) DeleteTag(ctx context.Context, id int) error {
	return mapEntError(r.client.Tag.DeleteOneID(id).Exec(ctx))
}

func (r *galleryRepository) UpdateImageTags(ctx context.Context, imageIDs []int, tagID int, add, single bool, allowed repository.GalleryImageAccess) error {
	return r.transaction(ctx, func(client *generated.Client) error {
		// The tag lock checks existence and prevents a delete from interleaving
		// with the relation changes.
		if add || single {
			_, err := client.Tag.Query().Where(tag.IDEQ(tagID)).ForShare().Only(ctx)
			if generated.IsNotFound(err) {
				return domain.Wrap(domain.KindValidation, "标签不存在", err)
			}
			if err != nil {
				return mapEntError(err)
			}
		}
		rows, err := client.Image.Query().Where(image.IDIn(imageIDs...)).
			Order(generated.Asc(image.FieldID)).ForUpdate().All(ctx)
		if err != nil {
			return mapEntError(err)
		}
		if len(rows) == 0 {
			return domain.Wrap(domain.KindValidation, "指定图片不存在", nil)
		}
		ids := make([]int, 0, len(rows))
		for _, row := range rows {
			if !allowed(row.UserID, row.UUID) {
				return domain.Wrap(domain.KindForbidden, "无权操作部分或全部图片", nil)
			}
			if row.Deleting {
				return domain.Wrap(domain.KindConflict, "图片正在删除", nil)
			}
			ids = append(ids, row.ID)
		}
		if single {
			exists, err := rows[0].QueryTags().Where(tag.IDEQ(tagID)).Exist(ctx)
			if err != nil {
				return mapEntError(err)
			}
			if add && exists {
				return domain.Wrap(domain.KindValidation, "图片已添加过该标签", nil)
			}
			if !add && !exists {
				return domain.Wrap(domain.KindValidation, "关联不存在", nil)
			}
		}
		update := client.Image.Update().Where(image.IDIn(ids...))
		if add {
			update.AddTagIDs(tagID)
		} else {
			update.RemoveTagIDs(tagID)
		}
		_, err = update.Save(ctx)
		return mapEntError(err)
	})
}
