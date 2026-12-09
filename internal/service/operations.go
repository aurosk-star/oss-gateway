package service

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type OperationsService struct {
	repo     repository.OperationsRepository
	settings repository.SettingsEditor
	now      func() time.Time
	release  releaseChecker
}

func NewOperationsService(repo repository.OperationsRepository, settings repository.SettingsEditor, now func() time.Time) *OperationsService {
	return &OperationsService{repo: repo, settings: settings, now: now}
}

func (s *OperationsService) Dashboard(ctx context.Context, actor domain.Principal) (repository.DashboardStats, error) {
	scope, err := statsScope(actor)
	if err != nil {
		return repository.DashboardStats{}, err
	}
	now := s.now()
	return s.repo.Dashboard(ctx, scope, statsDayStart(now), statsPeriods("dashboard", now))
}

func (s *OperationsService) ImageTrend(ctx context.Context, actor domain.Principal, period string) ([]repository.UploadTrendItem, error) {
	scope, err := statsScope(actor)
	if err != nil {
		return nil, err
	}
	switch period {
	case "day", "week", "month", "year":
	default:
		period = "month"
	}
	return s.repo.ImageTrend(ctx, scope, statsPeriods(period, s.now()))
}

func (s *OperationsService) GatewayOverview(ctx context.Context, actor domain.Principal) (repository.GatewayOverview, error) {
	scope, err := statsScope(actor)
	if err != nil {
		return repository.GatewayOverview{}, err
	}
	now := s.now()
	return s.repo.GatewayOverview(ctx, scope, statsDayStart(now), statsPeriods("dashboard", now))
}

func (s *OperationsService) GatewayUploadTrend(ctx context.Context, actor domain.Principal, period string) ([]repository.GatewayUploadTrendItem, error) {
	scope, err := statsScope(actor)
	if err != nil {
		return nil, err
	}
	if period == "dashboard" {
		period = "month"
	}
	return s.repo.GatewayUploadTrend(ctx, scope, statsPeriods(period, s.now()))
}

func statsScope(actor domain.Principal) (repository.ImageStatsScope, error) {
	if actor.APIToken {
		return repository.ImageStatsScope{}, domain.Wrap(domain.KindForbidden, "需要浏览器登录会话", nil)
	}
	if validGalleryAccount(actor) {
		if actor.Role == domain.RoleAdmin {
			return repository.ImageStatsScope{}, nil
		}
		return repository.ImageStatsScope{OwnerID: &actor.UserID}, nil
	}
	if actor.Role == domain.RoleGuest && validGalleryGuest(actor) {
		return repository.ImageStatsScope{OwnerID: &actor.UserID, OwnerUUID: actor.Username}, nil
	}
	return repository.ImageStatsScope{}, domain.Wrap(domain.KindForbidden, "无权查看图片统计", nil)
}

func statsDayStart(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
}

func statsPeriods(period string, now time.Time) []repository.ImageStatsPeriod {
	var start time.Time
	var periods, years, months, days int
	var label string
	switch period {
	case "day", "dashboard":
		start, periods, days, label = statsDayStart(now), 30, 1, "2006-01-02"
		if period == "dashboard" {
			periods = 7
		}
	case "week":
		start = statsDayStart(now).AddDate(0, 0, -(int(now.Weekday())+6)%7)
		periods, days, label = 12, 7, "2006-01-02"
	case "year":
		start = time.Date(now.Year(), 1, 1, 0, 0, 0, 0, now.Location())
		periods, years, label = 5, 1, "2006"
	default:
		start = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
		periods, months, label = 12, 1, "2006-01"
	}
	result := make([]repository.ImageStatsPeriod, 0, periods)
	for offset := 1 - periods; offset <= 0; offset++ {
		begin := start.AddDate(offset*years, offset*months, offset*days)
		result = append(result, repository.ImageStatsPeriod{Label: begin.Format(label), Start: begin, End: begin.AddDate(years, months, days)})
	}
	return result
}

func (s *OperationsService) RandomImages(ctx context.Context, limit int, model, tag string) ([]repository.RandomImage, error) {
	if limit < 1 || limit > 100 {
		return nil, domain.Wrap(domain.KindValidation, "limit 参数必须是 1 至 100 的整数", nil)
	}
	if model != "json" && model != "image" {
		return nil, domain.Wrap(domain.KindValidation, "model 参数可选 json 或 image", nil)
	}
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return nil, err
	}
	maximum := settings.RandomImageLimit
	if maximum < 1 || maximum > 100 {
		maximum = 20
	}
	if limit > maximum {
		return nil, domain.Wrap(domain.KindValidation, "limit 参数超过站点上限", nil)
	}
	tagMax := settings.TagMaxLength
	if tagMax < 1 || tagMax > 50 {
		tagMax = 10
	}
	if tag != "" && (!utf8.ValidString(tag) || strings.TrimSpace(tag) == "" || utf8.RuneCountInString(tag) > tagMax) {
		return nil, domain.Wrap(domain.KindValidation, "标签名称无效", nil)
	}
	if !settings.RandomGraph {
		return nil, domain.Wrap(domain.KindNotFound, "随机图功能未开启", nil)
	}
	if model == "image" {
		limit = 1
	}
	graph := repository.ResolveRandomGraph(settings)
	images, err := s.repo.RandomImages(ctx, repository.RandomImageFilter{
		UserIDs: graph.UserIDs, TagIDs: graph.TagIDs, Tag: tag, Limit: limit,
	})
	if err != nil {
		return nil, err
	}
	if len(images) == 0 {
		return nil, domain.Wrap(domain.KindNotFound, "暂无图片", nil)
	}
	return images, nil
}

func (s *OperationsService) RandomGraph(ctx context.Context, actor domain.Principal) (repository.RandomGraphSettings, error) {
	if !actor.CanManagePermission(domain.PermissionSettingAPI) {
		return repository.RandomGraphSettings{}, domain.Wrap(domain.KindForbidden, "无权查看随机图设置", nil)
	}
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return repository.RandomGraphSettings{}, err
	}
	users, tags, err := s.repo.RandomGraphOptions(ctx)
	if err != nil {
		return repository.RandomGraphSettings{}, err
	}
	return repository.RandomGraphSettings{Graph: repository.ResolveRandomGraph(settings), Users: users, Tags: tags}, nil
}

func (s *OperationsService) SaveRandomGraph(ctx context.Context, actor domain.Principal, graph repository.RandomGraph) error {
	if !actor.CanManagePermission(domain.PermissionSettingAPI) {
		return domain.Wrap(domain.KindForbidden, "无权修改随机图设置", nil)
	}
	if len(graph.UserIDs) > 1000 || len(graph.TagIDs) > 1000 {
		return domain.Wrap(domain.KindValidation, "随机图范围过大", nil)
	}
	if slices.ContainsFunc(graph.TagIDs, func(id int) bool { return id < 0 }) {
		return domain.Wrap(domain.KindValidation, "标签 ID 无效", nil)
	}
	users, tags := slices.Clone(graph.UserIDs), slices.Clone(graph.TagIDs)
	slices.Sort(users)
	slices.Sort(tags)
	return s.settings.Update(ctx, func(settings *domain.AuthSettings) error {
		settings.RandomGraphUserIDs = slices.Compact(users)
		settings.RandomGraphTagIDs = slices.Compact(tags)
		return nil
	})
}
