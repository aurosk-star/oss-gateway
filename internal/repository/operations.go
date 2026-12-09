package repository

import (
	"context"
	"time"

	"oneimg/internal/domain"
)

type ImageStatsScope struct {
	OwnerID   *int
	OwnerUUID string
}

type ImageStatsPeriod struct {
	Label      string
	Start, End time.Time
}

type UploadTrendItem struct {
	Date  string `json:"date"`
	Count int64  `json:"count"`
}

type GatewayUploadTrendItem struct {
	Date    string           `json:"date"`
	Images  int64            `json:"images"`
	Files   int64            `json:"files"`
	Formats map[string]int64 `json:"formats"`
}

type GatewayOverview struct {
	ImageCount       int64                    `json:"image_count"`
	FileCount        int64                    `json:"file_count"`
	TotalSize        int64                    `json:"total_size"`
	TodayUploads     int64                    `json:"today_uploads"`
	MonthUploads     int64                    `json:"month_uploads"`
	UploadTrend      []GatewayUploadTrendItem `json:"upload_trend"`
	FormatStats      []ImageFormatTotal       `json:"format_stats"`
	SizeDistribution []ImageSizeTotal         `json:"size_distribution"`
}

type ImageFormatTotal struct {
	Format string `json:"format"`
	Count  int64  `json:"count"`
	Size   int64  `json:"size"`
}

type ImageSizeTotal struct {
	Range string `json:"range"`
	Count int64  `json:"count"`
}

type DashboardStats struct {
	TotalImages      int64              `json:"total_images"`
	TotalSize        int64              `json:"total_size"`
	TodayUploads     int64              `json:"today_uploads"`
	MonthUploads     int64              `json:"month_uploads"`
	RecentImages     []GalleryImage     `json:"recent_images"`
	UploadTrend      []UploadTrendItem  `json:"upload_trend"`
	FormatStats      []ImageFormatTotal `json:"format_stats"`
	SizeDistribution []ImageSizeTotal   `json:"size_distribution"`
}

type RandomImageFilter struct {
	UserIDs []int
	TagIDs  []int
	Tag     string
	Limit   int
}

type RandomImage struct {
	Filename string `json:"image"`
	URL      string `json:"url"`
}

type RandomGraphUser struct {
	ID       int    `json:"id"`
	Username string `json:"username"`
}

type OperationsRepository interface {
	Dashboard(context.Context, ImageStatsScope, time.Time, []ImageStatsPeriod) (DashboardStats, error)
	ImageTrend(context.Context, ImageStatsScope, []ImageStatsPeriod) ([]UploadTrendItem, error)
	GatewayOverview(context.Context, ImageStatsScope, time.Time, []ImageStatsPeriod) (GatewayOverview, error)
	GatewayUploadTrend(context.Context, ImageStatsScope, []ImageStatsPeriod) ([]GatewayUploadTrendItem, error)
	RandomImages(context.Context, RandomImageFilter) ([]RandomImage, error)
	RandomGraphOptions(context.Context) ([]RandomGraphUser, []GalleryTag, error)
}

type RandomGraph struct {
	ID      int   `json:"id"`
	UserIDs []int `json:"user_ids"`
	TagIDs  []int `json:"tag_ids"`
}

type RandomGraphSettings struct {
	Graph RandomGraph       `json:"random_graph"`
	Users []RandomGraphUser `json:"user_ids"`
	Tags  []GalleryTag      `json:"tag_ids"`
}

func ResolveRandomGraph(settings domain.AuthSettings) RandomGraph {
	return RandomGraph{
		ID:      1,
		UserIDs: append([]int{}, settings.RandomGraphUserIDs...),
		TagIDs:  append([]int{}, settings.RandomGraphTagIDs...),
	}
}
