package service

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type GalleryTags struct {
	Total int                     `json:"total"`
	List  []repository.GalleryTag `json:"list"`
}

func (s *GalleryService) Tags(ctx context.Context) (GalleryTags, error) {
	tags, err := s.repo.ListTags(ctx)
	return GalleryTags{Total: len(tags), List: tags}, err
}

func (s *GalleryService) WriteTag(ctx context.Context, actor domain.Principal, id int, name string, update bool) (repository.GalleryTag, error) {
	permission := "tag:create"
	if update {
		permission = "tag:update"
	}
	if !actor.CanManagePermission(permission) {
		return repository.GalleryTag{}, domain.Wrap(domain.KindForbidden, "无操作权限", nil)
	}
	if update && id == 0 {
		return repository.GalleryTag{}, domain.Wrap(domain.KindForbidden, "默认标签不能更新", nil)
	}
	if strings.TrimSpace(name) == "" || !utf8.ValidString(name) || strings.ContainsRune(name, 0) {
		return repository.GalleryTag{}, domain.Wrap(domain.KindValidation, "标签名称不能为空且必须是有效文本", nil)
	}
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return repository.GalleryTag{}, err
	}
	maxLength := settings.TagMaxLength
	if maxLength < 1 || maxLength > 50 {
		maxLength = 10
	}
	if utf8.RuneCountInString(name) > maxLength {
		return repository.GalleryTag{}, domain.Wrap(domain.KindValidation, fmt.Sprintf("标签名称不能超过%d个字符", maxLength), nil)
	}
	return s.repo.WriteTag(ctx, id, name)
}

func (s *GalleryService) DeleteTag(ctx context.Context, actor domain.Principal, id int) error {
	if !actor.CanManagePermission("tag:delete") {
		return domain.Wrap(domain.KindForbidden, "无操作权限", nil)
	}
	if id == 0 {
		return domain.Wrap(domain.KindForbidden, "默认标签不能删除", nil)
	}
	return s.repo.DeleteTag(ctx, id)
}

func (s *GalleryService) UpdateImageTags(ctx context.Context, actor domain.Principal, ids []int, tagID int, add, single bool) error {
	if actor.APIToken {
		return domain.Wrap(domain.KindForbidden, "需要浏览器登录会话", nil)
	}
	ids, valid := galleryIDs(ids, 1000)
	if !valid || tagID < 1 || (single && len(ids) != 1) {
		return domain.Wrap(domain.KindValidation, "图片或标签ID无效", nil)
	}
	permission := "image:tag:delete"
	if add {
		permission = "image:tag:add"
	}
	return s.repo.UpdateImageTags(ctx, ids, tagID, add, single, func(ownerID int, ownerUUID string) bool {
		return CanAccessGalleryImage(actor, ownerID, ownerUUID, permission)
	})
}
