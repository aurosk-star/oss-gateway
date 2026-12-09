package service

import (
	"context"
	"strings"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type UserListCommand struct {
	Page     int
	Limit    int
	ID       int
	Username string
	Role     int
}

type CreateUserCommand struct {
	Username string
	Password string
	Role     int
}

type UserManagementService interface {
	List(context.Context, domain.Principal, UserListCommand) (repository.UserPage, error)
	Create(context.Context, domain.Principal, CreateUserCommand) (domain.User, error)
	Delete(context.Context, domain.Principal, int) error
	UpdateRole(context.Context, domain.Principal, int, int) error
	ResetPassword(context.Context, domain.Principal, int) (string, error)
	UpdatePermissions(context.Context, domain.Principal, int, []int, []string) error
	UpdateQuota(context.Context, domain.Principal, int, *int64) (UserQuotaResult, error)
	AccessPolicy(context.Context, domain.Principal) (domain.AccessPolicy, error)
}

type userManagementService struct {
	users    repository.UserManagementRepository
	settings repository.AuthSettingsRepository
	hasher   PasswordHasher
	secret   PasswordSecretSource
	storage  storagePolicyReader
}

func NewUserManagementService(users repository.UserManagementRepository, settings repository.AuthSettingsRepository, hasher PasswordHasher, secret PasswordSecretSource, storage ...repository.StorageBucketRepository) UserManagementService {
	s := &userManagementService{users: users, settings: settings, hasher: hasher, secret: secret}
	if len(storage) != 0 {
		s.storage = storage[0]
	}
	return s
}

func (s *userManagementService) List(ctx context.Context, actor domain.Principal, command UserListCommand) (repository.UserPage, error) {
	if err := requireAdmin(actor); err != nil {
		return repository.UserPage{}, err
	}
	if command.Page < 1 {
		command.Page = 1
	}
	if command.Limit < 1 || command.Limit > 100 {
		command.Limit = 20
	}
	if command.ID < 1 {
		command.ID = 0
	}
	command.Username = strings.TrimSpace(command.Username)
	page, err := s.users.List(ctx, repository.UserListFilter{Page: command.Page, Limit: command.Limit, ID: command.ID, Username: command.Username, Role: command.Role})
	if err != nil {
		return repository.UserPage{}, err
	}
	return s.summarizeUserPage(ctx, actor, page)
}

func (s *userManagementService) Create(ctx context.Context, actor domain.Principal, command CreateUserCommand) (domain.User, error) {
	if err := requireManagementPermission(actor, domain.PermissionUserCreate); err != nil {
		return domain.User{}, err
	}
	if err := validateNewAccount(command.Username, command.Password); err != nil {
		return domain.User{}, err
	}
	if command.Role != domain.RoleAdmin && command.Role != domain.RoleUser {
		return domain.User{}, domain.Wrap(domain.KindValidation, "参数校验失败", nil)
	}
	if command.Role == domain.RoleAdmin && !actor.IsSuperAdmin() && !actor.HasPermissionCode(domain.PermissionUserRoleUpdate) {
		return domain.User{}, domain.Wrap(domain.KindForbidden, "创建管理员需要 user:role:update 权限或超级管理员身份", nil)
	}
	hash, err := s.hasher.Hash(command.Password)
	if err != nil {
		return domain.User{}, domain.Wrap(domain.KindInternal, "密码加密失败", err)
	}
	created, err := s.users.Create(ctx, repository.CreateUserParams{Username: command.Username, PasswordHash: hash, Role: command.Role})
	if domain.IsKind(err, domain.KindConflict) {
		return domain.User{}, domain.Wrap(domain.KindValidation, "用户名已存在", err)
	}
	return created, err
}

func (s *userManagementService) Delete(ctx context.Context, actor domain.Principal, targetID int) error {
	if err := requireManagementPermission(actor, domain.PermissionUserDelete); err != nil {
		return err
	}
	if err := validateTarget(actor, targetID, "不能删除"); err != nil {
		return err
	}
	return s.users.Delete(ctx, targetID)
}

func (s *userManagementService) UpdateRole(ctx context.Context, actor domain.Principal, targetID, role int) error {
	if err := requireManagementPermission(actor, domain.PermissionUserRoleUpdate); err != nil {
		return err
	}
	if err := validateTarget(actor, targetID, "不能修改"); err != nil {
		return err
	}
	if role != domain.RoleAdmin && role != domain.RoleUser {
		return domain.Wrap(domain.KindValidation, "参数校验失败", nil)
	}
	if role == domain.RoleAdmin && !actor.IsSuperAdmin() {
		return domain.Wrap(domain.KindForbidden, "只有超级管理员可以授予管理员角色", nil)
	}
	return s.users.UpdateRole(ctx, targetID, role)
}

func (s *userManagementService) ResetPassword(ctx context.Context, actor domain.Principal, targetID int) (string, error) {
	if err := requireManagementPermission(actor, domain.PermissionUserReset); err != nil {
		return "", err
	}
	if err := validateTarget(actor, targetID, "不能重置"); err != nil {
		return "", err
	}
	newPassword, err := s.secret.Generate(12)
	if err != nil {
		return "", domain.Wrap(domain.KindInternal, "密码生成失败", err)
	}
	hash, err := s.hasher.Hash(newPassword)
	if err != nil {
		return "", domain.Wrap(domain.KindInternal, "密码加密失败", err)
	}
	if err := s.users.ResetUserPassword(ctx, targetID, hash, actor.IsSuperAdmin()); err != nil {
		return "", err
	}
	return newPassword, nil
}

func (s *userManagementService) UpdatePermissions(ctx context.Context, actor domain.Principal, targetID int, buckets []int, codes []string) error {
	if err := requireManagementPermission(actor, domain.PermissionUserUpdate); err != nil {
		return err
	}
	if targetID < 1 {
		return domain.Wrap(domain.KindValidation, "用户ID参数错误", nil)
	}
	if buckets == nil && codes == nil {
		return domain.Wrap(domain.KindValidation, "permission 或 codes 为必填项", nil)
	}
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return err
	}
	if codes != nil || !settings.MultiStorageSync {
		if err := validateTarget(actor, targetID, "不能修改"); err != nil {
			return err
		}
	}
	var uniqueBuckets []int
	if buckets != nil {
		uniqueBuckets = make([]int, 0, len(buckets))
		seen := make(map[int]struct{}, len(buckets))
		for _, bucketID := range buckets {
			if bucketID <= 0 {
				return domain.Wrap(domain.KindValidation, "存储源ID无效", nil)
			}
			if _, exists := seen[bucketID]; exists {
				continue
			}
			seen[bucketID] = struct{}{}
			uniqueBuckets = append(uniqueBuckets, bucketID)
		}
	}
	var validCodes []string
	if codes != nil {
		validCodes = make([]string, 0, len(codes))
		var unowned []string
		for _, code := range codes {
			name, known := domain.PermissionName(code)
			if !known {
				continue
			}
			if !actor.IsSuperAdmin() && !actor.HasPermissionCode(code) {
				unowned = append(unowned, name)
			}
			validCodes = append(validCodes, code)
		}
		if len(unowned) != 0 {
			return domain.Wrap(domain.KindForbidden, "不能授予自己未持有的权限："+strings.Join(unowned, "、"), nil)
		}
	}
	return s.users.UpdateUserPermissions(ctx, targetID, uniqueBuckets, validCodes)
}

func requireAdmin(actor domain.Principal) error {
	if !actor.CanManage() || actor.Role != domain.RoleAdmin {
		return domain.Wrap(domain.KindForbidden, "无权访问", nil)
	}
	return nil
}

func requireManagementPermission(actor domain.Principal, code string) error {
	if !actor.CanManagePermission(code) {
		name, _ := domain.PermissionName(code)
		return domain.Wrap(domain.KindForbidden, "无操作权限，需要权限: ["+name+"]", nil)
	}
	return nil
}

func validateTarget(actor domain.Principal, targetID int, action string) error {
	if targetID < 1 {
		return domain.Wrap(domain.KindValidation, "用户ID参数错误", nil)
	}
	if targetID == domain.SuperAdminID {
		return domain.Wrap(domain.KindValidation, action+"超级管理员账号", nil)
	}
	if actor.UserID == targetID {
		return domain.Wrap(domain.KindValidation, action+"当前登录用户", nil)
	}
	return nil
}
