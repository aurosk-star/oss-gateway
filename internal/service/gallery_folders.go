package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

func foldersUnavailable() error {
	return repository.FolderError(domain.KindForbidden, "folders_unavailable", "请登录后使用文件夹", nil)
}

func (s *GalleryService) validateFolderRead(ctx context.Context, actor domain.Principal, id int) error {
	if !validGalleryAccount(actor) {
		return foldersUnavailable()
	}
	_, err := s.repo.FindFolder(ctx, actor.UserID, id)
	return err
}

func (s *GalleryService) Folders(ctx context.Context, actor domain.Principal) (repository.GalleryFolderList, error) {
	if !validGalleryAccount(actor) || actor.APIToken {
		return repository.GalleryFolderList{}, foldersUnavailable()
	}
	return s.repo.ListFolders(ctx, actor.UserID)
}

func normalizeFolder(rawName string, rawDescription *string) (repository.GalleryFolderInput, error) {
	invalidName := repository.FolderError(domain.KindValidation, "invalid_folder_name", "文件夹名称须为 1–64 个字符，不能包含路径分隔符、控制字符或仅由点组成", nil)
	if !utf8.ValidString(rawName) || strings.ContainsFunc(rawName, func(r rune) bool {
		return r == '/' || r == '\\' || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}) {
		return repository.GalleryFolderInput{}, invalidName
	}
	name := norm.NFC.String(strings.TrimSpace(rawName))
	if utf8.RuneCountInString(name) > 64 || strings.Trim(name, ".") == "" {
		return repository.GalleryFolderInput{}, invalidName
	}
	sum := sha256.Sum256([]byte(norm.NFC.String(cases.Fold().String(name))))
	input := repository.GalleryFolderInput{Name: name, NameKey: hex.EncodeToString(sum[:])}
	if rawDescription != nil {
		description := strings.TrimSpace(strings.ReplaceAll(*rawDescription, "\r\n", "\n"))
		if !utf8.ValidString(*rawDescription) || utf8.RuneCountInString(description) > 500 || strings.ContainsFunc(strings.ReplaceAll(*rawDescription, "\r\n", "\n"), func(r rune) bool {
			return (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Cf, r)
		}) {
			return repository.GalleryFolderInput{}, repository.FolderError(domain.KindValidation, "invalid_folder_description", "文件夹描述最多 500 个字符，不能包含不可见控制字符", nil)
		}
		input.Description = &description
	}
	return input, nil
}

func (s *GalleryService) WriteFolder(ctx context.Context, actor domain.Principal, id int, name string, description *string) (repository.GalleryFolder, error) {
	if !validGalleryAccount(actor) || actor.APIToken {
		return repository.GalleryFolder{}, foldersUnavailable()
	}
	input, err := normalizeFolder(name, description)
	if err != nil {
		return repository.GalleryFolder{}, err
	}
	return s.repo.WriteFolder(ctx, actor.UserID, id, input)
}

func (s *GalleryService) RemoveFolder(ctx context.Context, actor domain.Principal, id int) error {
	if !validGalleryAccount(actor) || actor.APIToken {
		return foldersUnavailable()
	}
	return s.repo.RemoveFolder(ctx, actor.UserID, id)
}

type GalleryFolderDeletion struct {
	Deleted            bool `json:"deleted"`
	Deleting           bool `json:"deleting"`
	DeletedCount       int  `json:"deleted_count"`
	FailedCount        int  `json:"failed_count"`
	RemainingCount     int  `json:"remaining_count"`
	PendingUploadCount int  `json:"pending_upload_count"`
	Retryable          bool `json:"retryable"`
}

func (s *GalleryService) DeleteFolderWithImages(ctx context.Context, actor domain.Principal, id int, confirmName string) (GalleryFolderDeletion, error) {
	var result GalleryFolderDeletion
	if !validGalleryAccount(actor) || actor.APIToken {
		return result, foldersUnavailable()
	}
	if s.deleteImage == nil {
		return result, domain.Wrap(domain.KindUnavailable, "图片删除服务暂不可用", nil)
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	ids, deleted, err := s.repo.BeginFolderDeletion(ctx, actor.UserID, id, confirmName)
	if err != nil || deleted {
		result.Deleted = deleted
		return result, err
	}
	for _, imageID := range ids {
		if ctx.Err() != nil {
			break
		}
		switch err := s.deleteImage(ctx, actor, imageID); {
		case err == nil:
			result.DeletedCount++
		case !domain.IsKind(err, domain.KindNotFound):
			result.FailedCount++
		}
	}
	finishCtx, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	remaining, err := s.repo.FinishFolderDeletion(finishCtx, actor.UserID, id)
	if err != nil {
		return result, err
	}
	result.RemainingCount = remaining
	result.Deleted = remaining == 0
	result.Deleting = !result.Deleted
	result.Retryable = result.Deleting
	return result, nil
}

func (s *GalleryService) MoveImages(ctx context.Context, actor domain.Principal, ids []int, folderID int) (int, error) {
	if !validGalleryAccount(actor) || actor.APIToken {
		return 0, foldersUnavailable()
	}
	ids, valid := galleryIDs(ids, 100)
	if !valid || folderID < 0 {
		return 0, repository.FolderError(domain.KindValidation, "invalid_folder_move", "请选择 1–100 张图片及有效的目标文件夹", nil)
	}
	return s.repo.MoveImages(ctx, actor.UserID, ids, folderID)
}
