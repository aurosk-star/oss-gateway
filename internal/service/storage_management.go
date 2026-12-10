package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"
	"time"

	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type StorageBucketCommand struct {
	ID            int
	Name          string
	Type          string
	Capacity      int64
	PublicBaseURL string
	Config        map[string]string
}

type StorageBucketResult struct {
	ID                int               `json:"id"`
	Name              string            `json:"name"`
	Type              string            `json:"type"`
	Disabled          bool              `json:"disabled"`
	Capacity          int64             `json:"capacity"`
	Usage             int64             `json:"usage"`
	Reserved          int64             `json:"reserved"`
	PublicBaseURL     string            `json:"public_base_url"`
	CreatedAt         time.Time         `json:"created_at"`
	UpdatedAt         time.Time         `json:"updated_at"`
	Config            map[string]string `json:"config,omitempty"`
	SecretsConfigured bool              `json:"secrets_configured"`
}

type StorageDriverFactory interface {
	Probe(context.Context, domain.StorageBucket, map[string]string) error
}

type StorageManagementService interface {
	List(context.Context, domain.Principal) ([]StorageBucketResult, error)
	Create(context.Context, domain.Principal, StorageBucketCommand) (StorageBucketResult, error)
	Update(context.Context, domain.Principal, int, StorageBucketCommand) (StorageBucketResult, error)
	SetEnabled(context.Context, domain.Principal, int, bool) error
	Delete(context.Context, domain.Principal, int) error
	Test(context.Context, domain.Principal, StorageBucketCommand) error
	RolePolicies(context.Context, domain.Principal) (StorageAssignments, error)
	SaveRolePolicy(context.Context, domain.Principal, domain.RoleStoragePolicy) error
}

type storageManagementService struct {
	repository repository.StorageBucketRepository
	cipher     SecretCipher
	drivers    StorageDriverFactory
	settings   repository.AuthSettingsRepository
}

type StorageAssignments struct {
	MultiStorageSync bool                           `json:"multi_storage_sync"`
	GuestEnabled     bool                           `json:"guest_enabled"`
	DefaultStorageID int                            `json:"default_storage_id"`
	Buckets          []domain.AccessPolicyBucket    `json:"buckets"`
	Roles            []domain.RoleStorageAssignment `json:"roles"`
	CanEdit          bool                           `json:"can_edit"`
}

func NewStorageManagementService(repository repository.StorageBucketRepository, cipher SecretCipher, drivers StorageDriverFactory, settings ...repository.AuthSettingsRepository) StorageManagementService {
	s := &storageManagementService{repository: repository, cipher: cipher, drivers: drivers}
	if len(settings) != 0 {
		s.settings = settings[0]
	}
	return s
}

func (s *storageManagementService) List(ctx context.Context, actor domain.Principal) ([]StorageBucketResult, error) {
	if err := requireStoragePermission(actor, "storage:create"); err != nil && !actor.CanManagePermission("storage:update") && !actor.CanManagePermission("storage:delete") {
		return nil, err
	}
	buckets, err := s.repository.List(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]StorageBucketResult, 0, len(buckets))
	for _, bucket := range buckets {
		result = append(result, s.public(bucket))
	}
	return result, nil
}

func (s *storageManagementService) Create(ctx context.Context, actor domain.Principal, command StorageBucketCommand) (StorageBucketResult, error) {
	if err := requireStoragePermission(actor, "storage:create"); err != nil {
		return StorageBucketResult{}, err
	}
	if strings.EqualFold(strings.TrimSpace(command.Type), "default") {
		return StorageBucketResult{}, domain.Wrap(domain.KindValidation, "默认本地存储已由系统创建", nil)
	}
	bucket, config, err := s.validate(command)
	if err != nil {
		return StorageBucketResult{}, err
	}
	ciphertext, err := s.encryptConfig(config)
	if err != nil {
		return StorageBucketResult{}, err
	}
	bucket.ConfigCiphertext = ciphertext
	created, err := s.repository.Create(ctx, bucket)
	if err != nil {
		return StorageBucketResult{}, err
	}
	return s.public(created), nil
}

func (s *storageManagementService) Update(ctx context.Context, actor domain.Principal, id int, command StorageBucketCommand) (StorageBucketResult, error) {
	if err := requireStoragePermission(actor, "storage:update"); err != nil {
		return StorageBucketResult{}, err
	}
	if id <= 0 {
		return StorageBucketResult{}, domain.Wrap(domain.KindValidation, "存储源ID无效", nil)
	}
	if id == domain.LocalBucketID {
		return StorageBucketResult{}, domain.Wrap(domain.KindValidation, "默认存储桶不能编辑", nil)
	}
	current, err := s.repository.Get(ctx, id)
	if err != nil {
		return StorageBucketResult{}, err
	}
	if !strings.EqualFold(current.Type, command.Type) {
		return StorageBucketResult{}, domain.Wrap(domain.KindValidation, "存储源类型不可修改", nil)
	}
	command, err = s.mergeConfig(command, current)
	if err != nil {
		return StorageBucketResult{}, err
	}
	bucket, config, err := s.validate(command)
	if err != nil {
		return StorageBucketResult{}, err
	}
	if typ := bucket.Type; typ != "telegram" && bucket.Capacity > 0 && (bucket.Capacity < current.Usage || bucket.Capacity-current.Usage < current.Reserved) {
		return StorageBucketResult{}, domain.Wrap(domain.KindConflict, "容量不能低于当前用量与预留容量", nil)
	}
	bucket.ID = id
	bucket.Disabled = current.Disabled
	bucket.UpdatedAt = current.UpdatedAt
	bucket.ConfigCiphertext, err = s.encryptConfig(config)
	if err != nil {
		return StorageBucketResult{}, err
	}
	previous, err := s.decryptConfig(current.ConfigCiphertext)
	if err != nil {
		return StorageBucketResult{}, err
	}
	destinationChanged := false
	for _, key := range []string{"endpoint", "bucket", "root", "username", "chat_id"} {
		if strings.TrimRight(previous[key], "/") != strings.TrimRight(config[key], "/") {
			destinationChanged = true
			break
		}
	}
	if typ := bucket.Type; typ == "telegram" && previous["token"] != config["token"] {
		oldBot, _, oldValid := strings.Cut(previous["token"], ":")
		newBot, _, newValid := strings.Cut(config["token"], ":")
		// Telegram file references belong to the bot that received them.
		destinationChanged = destinationChanged || !oldValid || !newValid || oldBot == "" || oldBot != newBot
	}
	updated, err := s.repository.Update(ctx, id, bucket, destinationChanged)
	if err != nil {
		return StorageBucketResult{}, err
	}
	return s.public(updated), nil
}

func (s *storageManagementService) SetEnabled(ctx context.Context, actor domain.Principal, id int, enabled bool) error {
	if err := requireStoragePermission(actor, "storage:update"); err != nil {
		return err
	}
	if id <= 0 {
		return domain.Wrap(domain.KindValidation, "存储源ID无效", nil)
	}
	if id == domain.LocalBucketID && !enabled {
		return domain.Wrap(domain.KindValidation, "默认存储不可停用", nil)
	}
	return s.repository.SetDisabled(ctx, id, !enabled)
}

func (s *storageManagementService) Delete(ctx context.Context, actor domain.Principal, id int) error {
	if err := requireStoragePermission(actor, "storage:delete"); err != nil {
		return err
	}
	if id <= domain.LocalBucketID {
		return domain.Wrap(domain.KindValidation, "默认存储不可删除", nil)
	}
	bucket, err := s.repository.Get(ctx, id)
	if err != nil {
		return err
	}
	if bucket.Usage > 0 || bucket.Reserved > 0 {
		return domain.Wrap(domain.KindConflict, "存储源仍有文件或预留容量", nil)
	}
	return s.repository.Delete(ctx, id)
}

func (s *storageManagementService) Test(ctx context.Context, actor domain.Principal, command StorageBucketCommand) error {
	permission := "storage:create"
	if command.ID > 0 {
		permission = "storage:update"
	}
	if err := requireStoragePermission(actor, permission); err != nil {
		return err
	}
	if command.ID > 0 {
		current, err := s.repository.Get(ctx, command.ID)
		if err != nil {
			return err
		}
		if command.Type == "" {
			command.Type = current.Type
		}
		if command.Type != current.Type {
			return domain.Wrap(domain.KindValidation, "已存储的存储桶类型不能修改", nil)
		}
		command, err = s.mergeConfig(command, current)
		if err != nil {
			return err
		}
	}
	if command.Name == "" {
		command.Name = "连接测试"
	}
	bucket, config, err := s.validate(command)
	if err != nil {
		return err
	}
	return s.probe(ctx, bucket, config)
}

func (s *storageManagementService) probe(ctx context.Context, bucket domain.StorageBucket, config map[string]string) error {
	if s.drivers == nil {
		return errors.New("storage probe unavailable")
	}
	probeContext, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if err := s.drivers.Probe(probeContext, bucket, config); err != nil {
		message := "连接测试失败"
		if bucket.Type == "s3" || bucket.Type == "r2" {
			switch {
			case errors.Is(err, storage.ErrAccessDenied):
				message = "对象存储拒绝访问，请核对凭据和桶访问权限"
			case errors.Is(err, storage.ErrNotFound):
				message = "找不到存储桶，请核对桶名称和端点"
			case errors.Is(err, storage.ErrS3RequestRejected):
				message = "对象存储拒绝了请求，请核对端点、桶名称和签名区域"
			case errors.Is(err, context.DeadlineExceeded):
				message = "连接对象存储超时，请检查端点和网络"
			}
		}
		return domain.Wrap(domain.KindUnavailable, message, err)
	}
	return nil
}

func (s *storageManagementService) RolePolicies(ctx context.Context, actor domain.Principal) (StorageAssignments, error) {
	if err := requireAdmin(actor); err != nil {
		return StorageAssignments{}, err
	}
	settings := domain.AuthSettings{}
	if s.settings != nil {
		var err error
		settings, err = s.settings.Get(ctx)
		if err != nil {
			return StorageAssignments{}, err
		}
	}
	buckets, policies, err := storagePolicySnapshot(ctx, s.repository)
	if err != nil {
		return StorageAssignments{}, err
	}
	return StorageAssignments{MultiStorageSync: settings.MultiStorageSync, GuestEnabled: settings.Tourist, DefaultStorageID: settings.DefaultStorageID,
		Buckets: policyBucketSummaries(buckets), Roles: policyRoleSummaries(settings, buckets, policies), CanEdit: canEditStoragePolicy(actor)}, nil
}

func (s *storageManagementService) SaveRolePolicy(ctx context.Context, actor domain.Principal, policy domain.RoleStoragePolicy) error {
	if err := requireAdmin(actor); err != nil {
		return err
	}
	if !canEditStoragePolicy(actor) {
		return domain.Wrap(domain.KindForbidden, "需要上传与存储设置权限", nil)
	}
	if policy.Role != domain.RoleAdmin && policy.Role != domain.RoleUser && policy.Role != domain.RoleGuest {
		return domain.Wrap(domain.KindValidation, "角色无效", nil)
	}
	if policy.Mode != "legacy" && policy.Mode != "custom" {
		return domain.Wrap(domain.KindValidation, "存储策略模式无效", nil)
	}
	if policy.BucketIDs == nil || len(policy.BucketIDs) > 200 || (policy.Mode == "legacy" && len(policy.BucketIDs) > 0) {
		return domain.Wrap(domain.KindValidation, "请提交最多 200 个存储源 ID，默认策略必须为空数组", nil)
	}
	policy.BucketIDs = slices.Clone(policy.BucketIDs)
	slices.Sort(policy.BucketIDs)
	for index, id := range policy.BucketIDs {
		if id <= 0 || (index > 0 && id == policy.BucketIDs[index-1]) {
			return domain.Wrap(domain.KindValidation, "存储源 ID 必须为唯一正整数", nil)
		}
	}
	if s.settings != nil {
		// Initialize the singleton before the repository locks it.
		if _, err := s.settings.Get(ctx); err != nil {
			return err
		}
	}
	return s.repository.SaveRolePolicy(ctx, policy)
}

func canEditStoragePolicy(actor domain.Principal) bool {
	return actor.IsSuperAdmin() || actor.CanManage() && actor.HasPermissionCode(domain.PermissionSettingUpload)
}

func (s *storageManagementService) mergeConfig(command StorageBucketCommand, current domain.StorageBucket) (StorageBucketCommand, error) {
	previous, err := s.decryptConfig(current.ConfigCiphertext)
	if err != nil {
		return StorageBucketCommand{}, err
	}
	if endpoint := command.Config["endpoint"]; endpoint != "" && strings.TrimRight(endpoint, "/") != strings.TrimRight(previous["endpoint"], "/") {
		for key := range requiredStorageConfig(current.Type) {
			if isSecretStorageConfig(key) && strings.TrimSpace(command.Config[key]) == "" {
				return StorageBucketCommand{}, domain.Wrap(domain.KindValidation, "修改存储地址时请重新提供凭据", nil)
			}
		}
	}
	if previous == nil {
		previous = make(map[string]string)
	}
	for key, value := range command.Config {
		if isSecretStorageConfig(key) && strings.TrimSpace(value) == "" {
			continue
		}
		previous[key] = value
	}
	command.Config = previous
	return command, nil
}

func (s *storageManagementService) validate(command StorageBucketCommand) (domain.StorageBucket, map[string]string, error) {
	name, typ := strings.TrimSpace(command.Name), strings.ToLower(strings.TrimSpace(command.Type))
	if name == "" || len(name) > 100 {
		return domain.StorageBucket{}, nil, domain.Wrap(domain.KindValidation, "存储源名称无效", nil)
	}
	switch typ {
	case "default", "s3", "r2", "webdav", "ftp", "telegram":
	default:
		return domain.StorageBucket{}, nil, domain.Wrap(domain.KindValidation, "存储源类型无效", nil)
	}
	if command.Capacity < 0 {
		return domain.StorageBucket{}, nil, domain.Wrap(domain.KindValidation, "容量不能为负数", nil)
	}
	config := map[string]string{}
	for key, value := range command.Config {
		if _, allowed := requiredStorageConfig(typ)[key]; allowed || (typ == "s3" && key == "region") ||
			(typ == "r2" && (key == "cdn_domain" || key == "cdn_mode")) || (typ == "telegram" && key == "endpoint") {
			config[key] = strings.TrimSpace(value)
		}
	}
	if typ != "default" {
		for key, value := range requiredStorageConfig(typ) {
			if strings.TrimSpace(config[key]) == "" {
				return domain.StorageBucket{}, nil, domain.Wrap(domain.KindValidation, value, nil)
			}
		}
	}
	if typ == "s3" || typ == "r2" || typ == "webdav" || (typ == "telegram" && config["endpoint"] != "") {
		endpoint, err := url.Parse(config["endpoint"])
		if err != nil || (endpoint.Scheme != "https" && endpoint.Scheme != "http") || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.ForceQuery || endpoint.Fragment != "" {
			return domain.StorageBucket{}, nil, domain.Wrap(domain.KindValidation, "存储地址无效", nil)
		}
	}
	if typ == "s3" {
		s3Config := storage.Config{
			Type: typ, Endpoint: config["endpoint"], Bucket: config["bucket"], Region: config["region"],
			AccessKey: config["access_key"], SecretKey: config["secret_key"],
		}
		switch err := s3Config.Validate(); {
		case errors.Is(err, storage.ErrS3InvalidRegion):
			return domain.StorageBucket{}, nil, domain.Wrap(domain.KindValidation, "S3 签名区域格式无效，请填写服务商的 Region ID", err)
		case errors.Is(err, storage.ErrS3EndpointBucketMismatch):
			return domain.StorageBucket{}, nil, domain.Wrap(domain.KindValidation, "端点中的七牛空间名与桶名称不一致，请核对 S3 空间名", err)
		case err != nil:
			return domain.StorageBucket{}, nil, domain.Wrap(domain.KindValidation, "S3 配置无效", err)
		}
	}
	publicURL := strings.TrimSpace(command.PublicBaseURL)
	if typ == "r2" && (config["cdn_domain"] != "" || config["cdn_mode"] != "") {
		base, mode, err := normalizeBucketCDN(config["cdn_domain"], config["cdn_mode"])
		if err != nil {
			return domain.StorageBucket{}, nil, err
		}
		config["cdn_domain"], config["cdn_mode"] = base, mode
		publicURL = ""
		if mode == "public" {
			publicURL = base
		}
	}
	return domain.StorageBucket{Name: name, Type: typ, Capacity: command.Capacity, PublicBaseURL: publicURL}, config, nil
}

func (s *storageManagementService) encryptConfig(config map[string]string) (string, error) {
	if len(config) == 0 {
		return "", nil
	}
	raw, err := json.Marshal(config)
	if err != nil {
		return "", err
	}
	if s.cipher == nil {
		return "", errors.New("storage config cipher unavailable")
	}
	value, err := s.cipher.Encrypt(string(raw))
	if err != nil {
		return "", fmt.Errorf("encrypt storage config: %w", err)
	}
	return value, nil
}

func (s *storageManagementService) decryptConfig(ciphertext string) (map[string]string, error) {
	if strings.TrimSpace(ciphertext) == "" {
		return map[string]string{}, nil
	}
	if s.cipher == nil {
		return nil, errors.New("storage config cipher unavailable")
	}
	raw, err := s.cipher.Decrypt(ciphertext)
	if err != nil {
		return nil, err
	}
	var config map[string]string
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		return nil, err
	}
	return config, nil
}

func (s *storageManagementService) public(bucket domain.StorageBucket) StorageBucketResult {
	config := map[string]string{}
	if bucket.ConfigCiphertext != "" {
		if decoded, err := s.decryptConfig(bucket.ConfigCiphertext); err == nil {
			for key, value := range decoded {
				if !isSecretStorageConfig(key) {
					config[key] = value
				}
			}
		}
	}
	return StorageBucketResult{ID: bucket.ID, Name: bucket.Name, Type: bucket.Type, Disabled: bucket.Disabled, Capacity: bucket.Capacity, Usage: bucket.Usage, Reserved: bucket.Reserved, PublicBaseURL: bucket.PublicBaseURL, CreatedAt: bucket.CreatedAt, UpdatedAt: bucket.UpdatedAt, Config: config, SecretsConfigured: bucket.ConfigCiphertext != ""}
}

func isSecretStorageConfig(key string) bool {
	switch key {
	case "access_key", "secret_key", "username", "password", "token":
		return true
	}
	return false
}

func requiredStorageConfig(storageType string) map[string]string {
	switch storageType {
	case "s3", "r2":
		return map[string]string{"endpoint": "对象存储需要 endpoint", "bucket": "对象存储需要 bucket", "access_key": "对象存储需要 access_key", "secret_key": "对象存储需要 secret_key"}
	case "webdav":
		return map[string]string{"endpoint": "WebDAV 需要 endpoint", "username": "WebDAV 需要 username", "password": "WebDAV 需要 password"}
	case "ftp":
		return map[string]string{"endpoint": "FTP 需要 endpoint", "username": "FTP 需要 username", "password": "FTP 需要 password"}
	case "telegram":
		return map[string]string{"token": "Telegram 需要 token", "chat_id": "Telegram 需要 chat_id"}
	default:
		return nil
	}
}

func requireStoragePermission(actor domain.Principal, code string) error {
	if !actor.CanManagePermission(code) {
		return domain.Wrap(domain.KindForbidden, "无操作权限，需要权限: ["+code+"]", nil)
	}
	return nil
}

func normalizeBucketCDN(address, mode string) (string, string, error) {
	if mode == "" {
		mode = "public"
	}
	if mode != "public" && mode != "signed_proxy" {
		return "", "", domain.Wrap(domain.KindValidation, "R2 CDN 访问方式无效", nil)
	}
	if address == "" {
		return "", mode, nil
	}
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.User != nil || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(address, "\\\r\n\t") {
		return "", "", domain.Wrap(domain.KindValidation, "CDN 地址须为 HTTPS 自定义域名", nil)
	}
	host := strings.ToLower(u.Hostname())
	if !strings.Contains(host, ".") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".r2.cloudflarestorage.com") || net.ParseIP(host) != nil {
		return "", "", domain.Wrap(domain.KindValidation, "CDN 地址须为公网自定义域名", nil)
	}
	for _, segment := range strings.Split(u.Path, "/") {
		if segment == "." || segment == ".." {
			return "", "", domain.Wrap(domain.KindValidation, "CDN 路径不能包含相对目录", nil)
		}
	}
	return strings.TrimRight(u.String(), "/"), mode, nil
}
