package ent

import (
	"context"
	"strconv"
	"time"

	generated "oneimg/ent"
	"oneimg/ent/folder"
	"oneimg/ent/image"
	"oneimg/ent/user"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

func checkGalleryOwner(ctx context.Context, client *generated.Client, ownerID int, lock bool) error {
	query := client.User.Query().Where(user.IDEQ(ownerID))
	if lock {
		query.ForUpdate()
	}
	row, err := query.Only(ctx)
	if generated.IsNotFound(err) || (err == nil && row.Role == domain.RoleGuest) {
		return repository.FolderError(domain.KindForbidden, "folders_unavailable", "用户不存在或不能使用文件夹", err)
	}
	return mapEntError(err)
}

func ownedGalleryFolder(ctx context.Context, client *generated.Client, ownerID, folderID int, lock, includeRetired bool) (*generated.Folder, error) {
	query := client.Folder.Query().Where(folder.IDEQ(folderID), folder.UserIDEQ(ownerID))
	if !includeRetired {
		query.Where(folder.DeletedAtIsNil())
	}
	if lock {
		query.ForUpdate()
	}
	row, err := query.Only(ctx)
	if generated.IsNotFound(err) {
		return nil, repository.FolderError(domain.KindNotFound, "folder_not_found", "文件夹不存在", err)
	}
	return row, mapEntError(err)
}

func galleryFolderDeleting() error {
	return repository.FolderError(domain.KindConflict, "folder_deleting", "文件夹正在删除，不能添加、移动或重命名", nil)
}

func countGalleryFolder(ctx context.Context, client *generated.Client, row *generated.Folder) (repository.GalleryFolder, error) {
	count, err := client.Image.Query().Where(image.UserIDEQ(row.UserID), image.FolderIDEQ(row.ID), image.DeletingEQ(false)).Count(ctx)
	return mapGalleryFolder(row, count), mapEntError(err)
}

func mapGalleryFolder(row *generated.Folder, imageCount int) repository.GalleryFolder {
	return repository.GalleryFolder{
		ID: row.ID, Name: row.Name, Description: row.Description,
		ImageCount: imageCount, Deleting: row.Deleting, CreatedAt: row.CreatedAt,
	}
}

func (r *galleryRepository) ListFolders(ctx context.Context, ownerID int) (repository.GalleryFolderList, error) {
	if err := checkGalleryOwner(ctx, r.client, ownerID, false); err != nil {
		return repository.GalleryFolderList{}, err
	}
	folders, err := r.client.Folder.Query().Where(folder.UserIDEQ(ownerID), folder.DeletedAtIsNil()).Order(generated.Asc(folder.FieldID)).All(ctx)
	if err != nil {
		return repository.GalleryFolderList{}, mapEntError(err)
	}
	var counts []struct {
		FolderID int `json:"folder_id"`
		Count    int `json:"count"`
	}
	err = r.client.Image.Query().Where(image.UserIDEQ(ownerID), image.DeletingEQ(false)).
		GroupBy(image.FieldFolderID).Aggregate(generated.Count()).Scan(ctx, &counts)
	if err != nil {
		return repository.GalleryFolderList{}, mapEntError(err)
	}
	byID := make(map[int]int, len(counts))
	for _, count := range counts {
		byID[count.FolderID] = count.Count
	}
	result := repository.GalleryFolderList{
		Folders: make([]repository.GalleryFolder, 0, len(folders)),
		Total:   len(folders), UnfiledCount: byID[0],
	}
	for _, row := range folders {
		result.Folders = append(result.Folders, mapGalleryFolder(row, byID[row.ID]))
	}
	return result, nil
}

func (r *galleryRepository) FindFolder(ctx context.Context, ownerID, folderID int) (repository.GalleryFolder, error) {
	row, err := ownedGalleryFolder(ctx, r.client, ownerID, folderID, false, false)
	if err != nil {
		return repository.GalleryFolder{}, err
	}
	return mapGalleryFolder(row, 0), nil
}

func (r *galleryRepository) WriteFolder(ctx context.Context, ownerID, folderID int, input repository.GalleryFolderInput) (repository.GalleryFolder, error) {
	var result repository.GalleryFolder
	err := r.transaction(ctx, func(client *generated.Client) error {
		if err := checkGalleryOwner(ctx, client, ownerID, true); err != nil {
			return err
		}
		var row *generated.Folder
		var err error
		if folderID == 0 {
			count, err := client.Folder.Query().Where(folder.UserIDEQ(ownerID), folder.DeletedAtIsNil()).Count(ctx)
			if err != nil {
				return mapEntError(err)
			}
			if count >= 200 {
				return repository.FolderError(domain.KindConflict, "folder_limit", "每个账户最多创建 200 个文件夹", nil)
			}
			row, err = client.Folder.Create().SetUserID(ownerID).SetName(input.Name).SetNameKey(input.NameKey).SetNillableDescription(input.Description).Save(ctx)
			if err == nil {
				result = mapGalleryFolder(row, 0)
			}
			return mapGalleryFolderWriteError(err)
		}
		row, err = ownedGalleryFolder(ctx, client, ownerID, folderID, true, false)
		if err != nil {
			return err
		}
		if row.Deleting {
			return galleryFolderDeleting()
		}
		row, err = client.Folder.UpdateOne(row).SetName(input.Name).SetNameKey(input.NameKey).SetNillableDescription(input.Description).Save(ctx)
		if err != nil {
			return mapGalleryFolderWriteError(err)
		}
		result, err = countGalleryFolder(ctx, client, row)
		return err
	})
	return result, err
}

func mapGalleryFolderWriteError(err error) error {
	if generated.IsConstraintError(err) {
		return repository.FolderError(domain.KindConflict, "folder_name_exists", "已存在同名文件夹", err)
	}
	return mapEntError(err)
}

func retireGalleryFolder(ctx context.Context, client *generated.Client, row *generated.Folder) error {
	return mapEntError(client.Folder.UpdateOne(row).SetNameKey("deleted:" + strconv.Itoa(row.ID)).SetDeletedAt(time.Now()).SetDeleting(false).Exec(ctx))
}

func (r *galleryRepository) RemoveFolder(ctx context.Context, ownerID, folderID int) error {
	return r.transaction(ctx, func(client *generated.Client) error {
		if err := checkGalleryOwner(ctx, client, ownerID, true); err != nil {
			return err
		}
		row, err := ownedGalleryFolder(ctx, client, ownerID, folderID, true, false)
		if err != nil {
			return err
		}
		if row.Deleting {
			return galleryFolderDeleting()
		}
		if _, err := client.Image.Update().Where(image.UserIDEQ(ownerID), image.FolderIDEQ(folderID)).SetFolderID(0).Save(ctx); err != nil {
			return mapEntError(err)
		}
		return retireGalleryFolder(ctx, client, row)
	})
}

func (r *galleryRepository) BeginFolderDeletion(ctx context.Context, ownerID, folderID int, confirmName string) ([]int, bool, error) {
	var ids []int
	var deleted bool
	err := r.transaction(ctx, func(client *generated.Client) error {
		if err := checkGalleryOwner(ctx, client, ownerID, true); err != nil {
			return err
		}
		row, err := ownedGalleryFolder(ctx, client, ownerID, folderID, true, true)
		if err != nil {
			return err
		}
		if confirmName == "" || row.Name != confirmName {
			return repository.FolderError(domain.KindValidation, "folder_confirmation_mismatch", "请输入完整且完全一致的文件夹名称以确认删除图片", nil)
		}
		if row.DeletedAt != nil {
			deleted = true
			return nil
		}
		if !row.Deleting {
			if err := client.Folder.UpdateOne(row).SetDeleting(true).Exec(ctx); err != nil {
				return mapEntError(err)
			}
		}
		ids, err = client.Image.Query().Where(image.UserIDEQ(ownerID), image.FolderIDEQ(folderID)).
			Order(generated.Asc(image.FieldID)).Limit(20).IDs(ctx)
		return mapEntError(err)
	})
	return ids, deleted, err
}

func (r *galleryRepository) FinishFolderDeletion(ctx context.Context, ownerID, folderID int) (int, error) {
	var remaining int
	err := r.transaction(ctx, func(client *generated.Client) error {
		if err := checkGalleryOwner(ctx, client, ownerID, true); err != nil {
			return err
		}
		row, err := ownedGalleryFolder(ctx, client, ownerID, folderID, true, true)
		if err != nil || row.DeletedAt != nil {
			return err
		}
		if !row.Deleting {
			return repository.FolderError(domain.KindConflict, "folder_delete_incomplete", "文件夹尚未开始删除", nil)
		}
		remaining, err = client.Image.Query().Where(image.UserIDEQ(ownerID), image.FolderIDEQ(folderID)).Count(ctx)
		if err != nil {
			return mapEntError(err)
		}
		if remaining != 0 {
			return nil
		}
		return retireGalleryFolder(ctx, client, row)
	})
	return remaining, err
}

func (r *galleryRepository) MoveImages(ctx context.Context, ownerID int, ids []int, folderID int) (int, error) {
	var moved int
	err := r.transaction(ctx, func(client *generated.Client) error {
		if err := checkGalleryOwner(ctx, client, ownerID, true); err != nil {
			return err
		}
		if folderID != 0 {
			row, err := ownedGalleryFolder(ctx, client, ownerID, folderID, true, false)
			if err != nil {
				return err
			}
			if row.Deleting {
				return galleryFolderDeleting()
			}
		}
		rows, err := client.Image.Query().Where(image.UserIDEQ(ownerID), image.IDIn(ids...), image.DeletingEQ(false)).
			Order(generated.Asc(image.FieldID)).ForUpdate().All(ctx)
		if err != nil {
			return mapEntError(err)
		}
		if len(rows) != len(ids) {
			return repository.FolderError(domain.KindNotFound, "image_not_found", "图片不存在或不属于当前账户", nil)
		}
		sourceIDs := make([]int, 0, len(rows))
		for _, row := range rows {
			if row.FolderID > 0 {
				sourceIDs = append(sourceIDs, row.FolderID)
			}
		}
		if len(sourceIDs) > 0 {
			deleting, err := client.Folder.Query().Where(folder.UserIDEQ(ownerID), folder.IDIn(sourceIDs...), folder.DeletingEQ(true)).Exist(ctx)
			if err != nil {
				return mapEntError(err)
			}
			if deleting {
				return galleryFolderDeleting()
			}
		}
		moved, err = client.Image.Update().Where(image.UserIDEQ(ownerID), image.IDIn(ids...), image.FolderIDNEQ(folderID)).SetFolderID(folderID).Save(ctx)
		return mapEntError(err)
	})
	return moved, err
}
