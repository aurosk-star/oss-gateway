package service

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type GalleryService struct {
	repo        repository.GalleryRepository
	settings    repository.AuthSettingsRepository
	deleteImage func(context.Context, domain.Principal, int) error
}

func NewGalleryService(repo repository.GalleryRepository, settings repository.AuthSettingsRepository, deleteImage func(context.Context, domain.Principal, int) error) *GalleryService {
	return &GalleryService{repo: repo, settings: settings, deleteImage: deleteImage}
}

func CanAccessGalleryImage(actor domain.Principal, ownerID int, ownerUUID, requiredPermission string) bool {
	if actor.Role == domain.RoleGuest {
		return !actor.APIToken && validGalleryGuest(actor) && actor.UserID == ownerID && actor.Username == ownerUUID
	}
	if !validGalleryAccount(actor) {
		return false
	}
	if actor.APIToken {
		return actor.UserID == ownerID
	}
	if ownerID == domain.SuperAdminID && actor.UserID != ownerID {
		return false
	}
	if actor.UserID == ownerID || actor.IsSuperAdmin() {
		return true
	}
	return actor.Role == domain.RoleAdmin && requiredPermission != "" && actor.CanManagePermission(requiredPermission)
}

func validGalleryAccount(actor domain.Principal) bool {
	return actor.UserID > 0 && (actor.Role == domain.RoleUser || actor.Role == domain.RoleAdmin)
}

func validGalleryGuest(actor domain.Principal) bool {
	key, err := uuid.Parse(actor.Username)
	return actor.UserID < 0 && err == nil && key.Version() == 4 && key.String() == actor.Username
}

type GalleryListCommand struct {
	Page, Limit                                                    int
	Scope, Role, Deletion, Search, Tags, Bucket, SortBy, SortOrder string
	FolderID                                                       *int
	Managed                                                        bool
}

type GalleryPage struct {
	Images     []repository.GalleryImage `json:"images"`
	Total      int                       `json:"total"`
	Page       int                       `json:"page"`
	Limit      int                       `json:"limit"`
	TotalPages int                       `json:"total_pages"`
}

func (s *GalleryService) List(ctx context.Context, actor domain.Principal, command GalleryListCommand) (GalleryPage, error) {
	if !validGalleryAccount(actor) && (actor.Role != domain.RoleGuest || !validGalleryGuest(actor)) {
		return GalleryPage{}, domain.Wrap(domain.KindForbidden, "无权查看图库", nil)
	}
	scope := command.Scope
	if command.Managed {
		scope = "all"
	}
	if scope != "" && scope != "all" && scope != "mine" {
		return GalleryPage{}, domain.Wrap(domain.KindValidation, "图库范围无效", nil)
	}
	global := scope == "all" || (scope == "" && command.Role != "")
	filter := repository.GalleryFilter{FolderID: command.FolderID, Search: command.Search, SortBy: command.SortBy, Ascending: command.SortOrder == "asc"}
	if global {
		if actor.Role != domain.RoleAdmin || actor.APIToken {
			kind := domain.KindForbidden
			if scope == "" {
				kind = domain.KindValidation
			}
			return GalleryPage{}, domain.Wrap(kind, "仅管理员可查看总图库", nil)
		}
		switch command.Role {
		case "", "all":
		case "admin":
			filter.Role = domain.RoleAdmin
		case "user":
			filter.Role = domain.RoleUser
		case "guest":
			filter.Role = domain.RoleGuest
		default:
			return GalleryPage{}, domain.Wrap(domain.KindValidation, "上传者角色无效", nil)
		}
	}
	if !global || command.FolderID != nil {
		filter.OwnerID = &actor.UserID
		if actor.Role == domain.RoleGuest {
			filter.OwnerUUID = actor.Username
		}
	}
	if command.FolderID != nil && *command.FolderID != 0 {
		if err := s.validateFolderRead(ctx, actor, *command.FolderID); err != nil {
			return GalleryPage{}, err
		}
	}
	switch command.Deletion {
	case "", "active", "deleting":
		deleting := command.Deletion == "deleting"
		filter.Deleting = &deleting
	case "all":
	default:
		return GalleryPage{}, domain.Wrap(domain.KindValidation, "删除状态筛选无效", nil)
	}
	if command.Bucket != "" && command.Bucket != "all" && command.Bucket != "null" {
		bucketID, err := strconv.Atoi(command.Bucket)
		if err != nil || bucketID < 1 {
			return GalleryPage{}, domain.Wrap(domain.KindValidation, "存储桶ID无效", err)
		}
		filter.BucketID = bucketID
	}
	if command.Tags != "" {
		if len(command.Tags) > 4096 {
			return GalleryPage{}, domain.Wrap(domain.KindValidation, "标签筛选参数过长", nil)
		}
		for value := range strings.SplitSeq(command.Tags, ",") {
			id, err := strconv.Atoi(strings.TrimSpace(value))
			if err != nil {
				return GalleryPage{}, domain.Wrap(domain.KindValidation, "标签ID格式错误", err)
			}
			if id == 0 {
				filter.Untagged = true
			} else if id > 0 {
				filter.TagIDs = append(filter.TagIDs, id)
			}
		}
	}
	page, limit := max(command.Page, 1), command.Limit
	if limit < 1 || limit > 100 {
		limit = 20
	}
	if page-1 > math.MaxInt/limit {
		return GalleryPage{}, domain.Wrap(domain.KindValidation, "页码超出范围", nil)
	}
	filter.Limit, filter.Offset = limit, (page-1)*limit
	images, total, err := s.repo.ListImages(ctx, filter)
	if err != nil {
		return GalleryPage{}, err
	}
	return GalleryPage{Images: images, Total: total, Page: page, Limit: limit, TotalPages: (total + limit - 1) / limit}, nil
}

func (s *GalleryService) Detail(ctx context.Context, actor domain.Principal, id int) (repository.GalleryImage, error) {
	return s.repo.GetImage(ctx, id, func(ownerID int, ownerUUID string) bool {
		return CanAccessGalleryImage(actor, ownerID, ownerUUID, "")
	})
}

func galleryIDs(ids []int, limit int) ([]int, bool) {
	if len(ids) < 1 || len(ids) > limit {
		return nil, false
	}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	if ids[0] < 1 {
		return nil, false
	}
	return slices.Compact(ids), true
}
