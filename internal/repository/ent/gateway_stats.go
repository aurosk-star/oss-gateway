package ent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"oneimg/internal/repository"
)

func (r *operationsRepository) GatewayOverview(ctx context.Context, scope repository.ImageStatsScope, today time.Time, periods []repository.ImageStatsPeriod) (repository.GatewayOverview, error) {
	month := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, today.Location())
	source, args := gatewayStatsSource(scope, []any{today, today.AddDate(0, 0, 1), month, month.AddDate(0, 1, 0)})
	var result repository.GatewayOverview
	var counts [len(imageSizeLabels)]int64
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*) FILTER (WHERE is_image),
		COUNT(*) FILTER (WHERE NOT is_image), COALESCE(SUM(file_size), 0),
		COUNT(*) FILTER (WHERE created_at >= $1 AND created_at < $2),
		COUNT(*) FILTER (WHERE created_at >= $3 AND created_at < $4),`+sizeBoundariesSQL+
		" FROM "+source, args...).Scan(
		&result.ImageCount, &result.FileCount, &result.TotalSize, &result.TodayUploads, &result.MonthUploads,
		&counts[0], &counts[1], &counts[2], &counts[3], &counts[4], &counts[5],
	)
	if err != nil {
		return repository.GatewayOverview{}, mapEntError(err)
	}
	for index, label := range imageSizeLabels {
		result.SizeDistribution = append(result.SizeDistribution, repository.ImageSizeTotal{Range: label, Count: counts[index]})
	}
	source, args = gatewayStatsSource(scope, nil)
	result.FormatStats, err = r.countFormats(ctx, source, args)
	if err != nil {
		return repository.GatewayOverview{}, err
	}
	result.UploadTrend, err = r.GatewayUploadTrend(ctx, scope, periods)
	if err != nil {
		return repository.GatewayOverview{}, err
	}
	return result, nil
}

func (r *operationsRepository) GatewayUploadTrend(ctx context.Context, scope repository.ImageStatsScope, periods []repository.ImageStatsPeriod) ([]repository.GatewayUploadTrendItem, error) {
	items := make([]repository.GatewayUploadTrendItem, len(periods))
	if len(periods) == 0 {
		return items, nil
	}
	bins := make([]string, 0, 2*len(periods))
	args := make([]any, 0, 2*len(periods)+2)
	for index, period := range periods {
		window := fmt.Sprintf("created_at >= $%d AND created_at < $%d", len(args)+1, len(args)+2)
		bins = append(bins, "COUNT(*) FILTER (WHERE is_image AND "+window+")",
			"COUNT(*) FILTER (WHERE NOT is_image AND "+window+")")
		args = append(args, period.Start, period.End)
		items[index] = repository.GatewayUploadTrendItem{Date: period.Label, Formats: make(map[string]int64)}
	}
	source, args := gatewayStatsSource(scope, args)
	query := fmt.Sprintf("SELECT mime_type, %s FROM %s WHERE created_at >= $1 AND created_at < $%d GROUP BY mime_type", strings.Join(bins, ", "), source, 2*len(periods))
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, mapEntError(err)
	}
	defer rows.Close()

	var format string
	counts := make([][2]int64, len(periods))
	destinations := []any{&format}
	for i := range counts {
		destinations = append(destinations, &counts[i][0], &counts[i][1])
	}
	for rows.Next() {
		if err := rows.Scan(destinations...); err != nil {
			return nil, mapEntError(err)
		}
		for i, count := range counts {
			images, files := count[0], count[1]
			items[i].Images += images
			items[i].Files += files
			if images+files > 0 {
				items[i].Formats[format] = images + files
			}
		}
	}
	return items, mapEntError(rows.Err())
}

func gatewayStatsSource(scope repository.ImageStatsScope, args []any) (string, []any) {
	ownerParameter := len(args) + 1
	imageWhere, args := imageStatsWhere(scope, args)
	source := "(SELECT true AS is_image, file_size, mime_type, created_at FROM images WHERE " + imageWhere
	// Guest scopes have an image identity and cannot own private files.
	if scope.OwnerUUID == "" {
		source += " UNION ALL SELECT false, file_size, mime_type, created_at FROM private_files WHERE status = 'ready'"
		if scope.OwnerID != nil {
			source += fmt.Sprintf(" AND user_id = $%d", ownerParameter)
		}
	}
	return source + ") AS objects", args
}
