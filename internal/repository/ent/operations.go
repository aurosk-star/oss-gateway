package ent

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	generated "oneimg/ent"
	"oneimg/ent/image"
	"oneimg/ent/tag"
	"oneimg/ent/user"
	"oneimg/internal/repository"
)

type operationsRepository struct {
	client *generated.Client
	db     *sql.DB
}

func NewOperationsRepository(client *generated.Client, db *sql.DB) repository.OperationsRepository {
	return &operationsRepository{client: client, db: db}
}

const sizeBoundariesSQL = `
	COUNT(*) FILTER (WHERE file_size < 102400),
	COUNT(*) FILTER (WHERE file_size >= 102400 AND file_size < 512000),
	COUNT(*) FILTER (WHERE file_size >= 512000 AND file_size < 1048576),
	COUNT(*) FILTER (WHERE file_size >= 1048576 AND file_size < 5242880),
	COUNT(*) FILTER (WHERE file_size >= 5242880 AND file_size < 10485760),
	COUNT(*) FILTER (WHERE file_size >= 10485760)`

var imageSizeLabels = [...]string{
	"< 100KB", "100KB - 500KB", "500KB - 1MB", "1MB - 5MB", "5MB - 10MB", "> 10MB",
}

func (r *operationsRepository) Dashboard(ctx context.Context, scope repository.ImageStatsScope, today time.Time, periods []repository.ImageStatsPeriod) (repository.DashboardStats, error) {
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, today.Location())
	where, args := imageStatsWhere(scope, []any{today, today.AddDate(0, 0, 1), month, month.AddDate(0, 1, 0)})
	var result repository.DashboardStats
	var counts [len(imageSizeLabels)]int64
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(file_size),0),
		COUNT(*) FILTER (WHERE created_at >= $1 AND created_at < $2),
		COUNT(*) FILTER (WHERE created_at >= $3 AND created_at < $4),`+sizeBoundariesSQL+
		" FROM images WHERE "+where, args...).Scan(
		&result.TotalImages, &result.TotalSize, &result.TodayUploads, &result.MonthUploads,
		&counts[0], &counts[1], &counts[2], &counts[3], &counts[4], &counts[5],
	)
	if err != nil {
		return repository.DashboardStats{}, mapEntError(err)
	}
	for i, label := range imageSizeLabels {
		result.SizeDistribution = append(result.SizeDistribution, repository.ImageSizeTotal{Range: label, Count: counts[i]})
	}

	active := false
	recent := repository.GalleryFilter{OwnerID: scope.OwnerID, OwnerUUID: scope.OwnerUUID, Deleting: &active}
	rows, err := galleryImageEdges(filterGalleryImages(r.client.Image.Query(), recent).
		Order(generated.Desc(image.FieldCreatedAt, image.FieldID)).Limit(10)).All(ctx)
	if err != nil {
		return repository.DashboardStats{}, mapEntError(err)
	}
	result.RecentImages, err = (&galleryRepository{client: r.client}).galleryImages(ctx, rows)
	if err != nil {
		return repository.DashboardStats{}, err
	}
	result.UploadTrend, err = r.ImageTrend(ctx, scope, periods)
	if err != nil {
		return repository.DashboardStats{}, err
	}
	result.FormatStats, err = r.formatStats(ctx, scope)
	if err != nil {
		return repository.DashboardStats{}, err
	}
	return result, nil
}

func imageStatsWhere(scope repository.ImageStatsScope, args []any) (string, []any) {
	where := "NOT deleting"
	if scope.OwnerID != nil {
		args = append(args, *scope.OwnerID)
		where += fmt.Sprintf(" AND user_id = $%d", len(args))
	}
	if scope.OwnerUUID != "" {
		args = append(args, scope.OwnerUUID)
		where += fmt.Sprintf(" AND uuid = $%d", len(args))
	}
	return where, args
}

func (r *operationsRepository) formatStats(ctx context.Context, scope repository.ImageStatsScope) ([]repository.ImageFormatTotal, error) {
	where, args := imageStatsWhere(scope, nil)
	return r.countFormats(ctx, "images WHERE "+where, args)
}

func (r *operationsRepository) countFormats(ctx context.Context, source string, args []any) ([]repository.ImageFormatTotal, error) {
	rows, err := r.db.QueryContext(ctx, "SELECT mime_type, COUNT(*), COALESCE(SUM(file_size),0) FROM "+
		source+" GROUP BY mime_type ORDER BY mime_type", args...)
	if err != nil {
		return nil, mapEntError(err)
	}
	defer rows.Close()
	formats := make([]repository.ImageFormatTotal, 0)
	for rows.Next() {
		var format repository.ImageFormatTotal
		if err := rows.Scan(&format.Format, &format.Count, &format.Size); err != nil {
			return nil, mapEntError(err)
		}
		formats = append(formats, format)
	}
	return formats, mapEntError(rows.Err())
}

func (r *operationsRepository) ImageTrend(ctx context.Context, scope repository.ImageStatsScope, periods []repository.ImageStatsPeriod) ([]repository.UploadTrendItem, error) {
	items := make([]repository.UploadTrendItem, len(periods))
	if len(periods) == 0 {
		return items, nil
	}
	bins, args, counts := make([]string, 0, len(periods)), make([]any, 0, len(periods)*2+2), make([]any, len(periods))
	for i, period := range periods {
		bins = append(bins, fmt.Sprintf("COUNT(*) FILTER (WHERE created_at >= $%d AND created_at < $%d)", len(args)+1, len(args)+2))
		args = append(args, period.Start, period.End)
		items[i].Date = period.Label
		counts[i] = &items[i].Count
	}
	where, args := imageStatsWhere(scope, args)
	rangeStart := 1
	rangeEnd := len(periods) * 2
	statement := fmt.Sprintf("SELECT %s FROM images WHERE %s AND created_at >= $%d AND created_at < $%d", strings.Join(bins, ", "), where, rangeStart, rangeEnd)
	if err := r.db.QueryRowContext(ctx, statement, args...).Scan(counts...); err != nil {
		return nil, mapEntError(err)
	}
	return items, nil
}

func (r *operationsRepository) RandomImages(ctx context.Context, filter repository.RandomImageFilter) ([]repository.RandomImage, error) {
	active := false
	tags := repository.GalleryFilter{Deleting: &active}
	for _, id := range filter.TagIDs {
		if id == 0 {
			tags.Untagged = true
		} else {
			tags.TagIDs = append(tags.TagIDs, id)
		}
	}
	query := filterGalleryImages(r.client.Image.Query(), tags).Where(image.URLHasPrefix("/uploads/"))
	if len(filter.UserIDs) > 0 {
		query.Where(image.UserIDIn(filter.UserIDs...))
	}
	switch filter.Tag {
	case "":
	case "默认标签":
		query.Where(image.Not(image.HasTags()))
	default:
		query.Where(image.HasTagsWith(tag.NameEQ(filter.Tag)))
	}
	// All tag filters use EXISTS predicates, so each image occurs once.
	selected, err := query.Unique(false).Order(func(s *entsql.Selector) {
		s.OrderExpr(entsql.Expr("random()"))
	}).Limit(filter.Limit).Select(image.FieldFilename, image.FieldURL).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	images := make([]repository.RandomImage, 0, len(selected))
	for _, item := range selected {
		images = append(images, repository.RandomImage{Filename: item.Filename, URL: item.URL})
	}
	return images, nil
}

func (r *operationsRepository) RandomGraphOptions(ctx context.Context) ([]repository.RandomGraphUser, []repository.GalleryTag, error) {
	rows, err := r.client.User.Query().Order(generated.Asc(user.FieldID)).Select(user.FieldID, user.FieldUsername).All(ctx)
	if err != nil {
		return nil, nil, mapEntError(err)
	}
	users := make([]repository.RandomGraphUser, 0, len(rows))
	for _, row := range rows {
		users = append(users, repository.RandomGraphUser{ID: row.ID, Username: row.Username})
	}
	tags, err := (&galleryRepository{client: r.client}).ListTags(ctx)
	return users, tags, err
}
