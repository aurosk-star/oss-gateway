//go:build integration

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"oneimg/ent/image"
	"oneimg/ent/privatefile"
	"oneimg/ent/user"
	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
	"oneimg/internal/repository"
)

func TestOperationsDashboardAccessAndRandomGraph(t *testing.T) {
	t.Setenv("LOCAL_STORAGE_ROOT", t.TempDir())
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	application, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = application.Close() })
	ctx := t.Context()
	client := application.entClient
	handler := application.Handler()
	verifyContractRoutes(t, handler.(*gin.Engine))
	admin := loginCookie(t, handler, cfg.DefaultAdminUsername, cfg.DefaultAdminPassword)
	username := "ops-user-" + uuid.NewString()[:8]
	created := performAppRequest(t, handler, http.MethodPost, "/api/users/Add", fmt.Sprintf(`{"username":%q,"password":"operations-test-password","role":%d}`, username, domain.RoleUser), admin)
	if created.Code != http.StatusOK {
		t.Fatalf("create user: %d %s", created.Code, created.Body)
	}
	regular := loginCookie(t, handler, username, "operations-test-password")
	owner := client.User.Query().Where(user.UsernameEQ(username)).OnlyX(ctx)
	t.Cleanup(func() { _ = client.User.DeleteOneID(owner.ID).Exec(context.Background()) })

	for _, path := range []string{"/api/stats/dashboard", "/api/stats/images", "/api/stats/overview", "/api/stats/uploads", "/api/system/version", "/api/settings/randomGraph"} {
		if response := performAppRequest(t, handler, http.MethodGet, path, "", nil); response.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous %s: %d %s", path, response.Code, response.Body)
		}
	}
	if response := performAppRequest(t, handler, http.MethodPost, "/api/settings/randomGraph", `{"user_ids":[],"tag_ids":[]}`, regular); response.Code != http.StatusForbidden {
		t.Fatalf("regular random graph edit: %d %s", response.Code, response.Body)
	}
	if response := performAppRequest(t, handler, http.MethodGet, "/api/system/version", "", regular); response.Code != http.StatusForbidden {
		t.Fatalf("regular version check: %d %s", response.Code, response.Body)
	}
	if response := performAppRequest(t, handler, http.MethodGet, "/api/system/version", "", admin); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"current_version"`) {
		t.Fatalf("version check: %d %s", response.Code, response.Body)
	}
	if response := performAppRequest(t, handler, http.MethodGet, "/api/images/random", "", nil); response.Code != http.StatusNotFound {
		t.Fatalf("disabled random image: %d %s", response.Code, response.Body)
	}

	adminImage := uploadTestPNG(t, handler, admin)
	regularImage := uploadTestPNG(t, handler, regular)
	t.Cleanup(func() {
		_, _ = client.Image.Delete().Where(image.IDIn(adminImage.ID, regularImage.ID)).Exec(context.Background())
	})
	sourcePath := fmt.Sprintf("/api/images/%d/access-source", regularImage.ID)
	body := `{"bucket_id":1}`
	if response := performAppRequest(t, handler, http.MethodPut, sourcePath, body, regular); response.Code != http.StatusOK {
		t.Fatalf("switch access source: %d %s", response.Code, response.Body)
	}
	if selected := client.Image.GetX(ctx, regularImage.ID).AccessBucketID; selected != domain.LocalBucketID {
		t.Fatalf("access bucket = %d, want %d", selected, domain.LocalBucketID)
	}
	if response := performAppRequest(t, handler, http.MethodGet, regularImage.URL, "", nil); response.Code != http.StatusOK {
		t.Fatalf("stable URL after source switch: %d", response.Code)
	}
	forbiddenPath := fmt.Sprintf("/api/images/%d/access-source", adminImage.ID)
	if response := performAppRequest(t, handler, http.MethodPut, forbiddenPath, body, regular); response.Code != http.StatusForbidden {
		t.Fatalf("cross-account source switch: %d %s", response.Code, response.Body)
	}
	response := performAppRequest(t, handler, http.MethodGet, "/api/stats/dashboard", "", regular)
	var dashboard struct {
		Success bool
		Data    struct {
			TotalImages  int                   `json:"total_images"`
			RecentImages []struct{ ID int }    `json:"recent_images"`
			UploadTrend  []struct{ Count int } `json:"upload_trend"`
		}
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &dashboard) != nil ||
		!dashboard.Success || dashboard.Data.TotalImages != 1 || len(dashboard.Data.RecentImages) != 1 ||
		dashboard.Data.RecentImages[0].ID != regularImage.ID || len(dashboard.Data.UploadTrend) != 7 ||
		dashboard.Data.UploadTrend[6].Count != 1 {
		t.Fatalf("scoped dashboard: %d %s", response.Code, response.Body)
	}
	for period, length := range map[string]int{"day": 30, "week": 12, "month": 12, "year": 5} {
		response := performAppRequest(t, handler, http.MethodGet, "/api/stats/images?period="+period, "", regular)
		var trend struct{ Data []struct{ Count int } }
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &trend) != nil || len(trend.Data) != length || trend.Data[length-1].Count != 1 {
			t.Fatalf("%s trend: %d %s", period, response.Code, response.Body)
		}
	}

	for _, fixture := range []struct {
		owner  int
		status privatefile.Status
	}{
		{owner.ID, privatefile.StatusReady},
		{owner.ID, privatefile.StatusPending},
		{owner.ID, privatefile.StatusDeleting},
		{domain.SuperAdminID, privatefile.StatusReady},
	} {
		file := client.PrivateFile.Create().SetUserID(fixture.owner).SetStatus(fixture.status).
			SetBucketID(1).SetObjectKey("private-files/" + uuid.NewString()).SetFilename("private-test.pdf").
			SetMimeType("application/pdf").SetFileSize(150000).SetStoredSize(150032).SaveX(ctx)
		t.Cleanup(func() { _ = client.PrivateFile.DeleteOneID(file.ID).Exec(context.Background()) })
	}
	overviewResponse := performAppRequest(t, handler, http.MethodGet, "/api/stats/overview", "", regular)
	type trendPoint struct {
		Images, Files int
		Formats       map[string]int64
	}
	var overview struct {
		Data struct {
			ImageCount       int                           `json:"image_count"`
			FileCount        int                           `json:"file_count"`
			TotalSize        int64                         `json:"total_size"`
			TodayUploads     int                           `json:"today_uploads"`
			MonthUploads     int                           `json:"month_uploads"`
			UploadTrend      []trendPoint                  `json:"upload_trend"`
			FormatStats      []repository.ImageFormatTotal `json:"format_stats"`
			SizeDistribution []repository.ImageSizeTotal   `json:"size_distribution"`
		}
	}
	if overviewResponse.Code != http.StatusOK || json.Unmarshal(overviewResponse.Body.Bytes(), &overview) != nil {
		t.Fatalf("gateway overview: %d %s", overviewResponse.Code, overviewResponse.Body)
	}
	stats := overview.Data
	if stats.ImageCount != 1 || stats.FileCount != 1 || stats.TotalSize != client.Image.GetX(ctx, regularImage.ID).FileSize+150000 ||
		stats.TodayUploads != 2 || stats.MonthUploads != 2 || len(stats.UploadTrend) != 7 ||
		stats.UploadTrend[6].Images != 1 || stats.UploadTrend[6].Files != 1 || len(stats.FormatStats) != 2 ||
		stats.FormatStats[0].Format != "application/pdf" || stats.FormatStats[0].Count != 1 ||
		len(stats.SizeDistribution) != 6 || stats.SizeDistribution[1].Count != 1 ||
		strings.Contains(overviewResponse.Body.String(), "private-test.pdf") {
		t.Fatalf("incorrect private file statistics or file information exposed: %s", overviewResponse.Body)
	}
	imageFormat := client.Image.GetX(ctx, regularImage.ID).MimeType
	expectedFormats := map[string]int64{imageFormat: 1, "application/pdf": 1}
	if !maps.Equal(stats.UploadTrend[6].Formats, expectedFormats) || len(stats.UploadTrend[0].Formats) != 0 {
		t.Fatalf("incorrect scoped format counts: %s", overviewResponse.Body)
	}
	for period, length := range map[string]int{"day": 30, "week": 12, "month": 12, "year": 5} {
		response := performAppRequest(t, handler, http.MethodGet, "/api/stats/uploads?period="+period, "", regular)
		var trend struct{ Data []trendPoint }
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &trend) != nil ||
			len(trend.Data) != length || trend.Data[length-1].Images != 1 || trend.Data[length-1].Files != 1 ||
			!maps.Equal(trend.Data[length-1].Formats, expectedFormats) {
			t.Fatalf("%s gateway trend: %d %s", period, response.Code, response.Body)
		}
	}

	if response := performAppRequest(t, handler, http.MethodGet, "/api/images/random?limit=101", "", nil); response.Code != http.StatusBadRequest {
		t.Fatalf("invalid limit: %d %s", response.Code, response.Body)
	}
	before := client.AuthSetting.GetX(ctx, 1)
	t.Cleanup(func() {
		_ = client.AuthSetting.UpdateOneID(1).SetRandomGraph(before.RandomGraph).
			SetRandomGraphUserIds(before.RandomGraphUserIds).SetRandomGraphTagIds(before.RandomGraphTagIds).Exec(context.Background())
	})
	for _, item := range []struct{ path, body string }{
		{"/api/settings/randomGraph", fmt.Sprintf(`{"user_ids":[%d],"tag_ids":[0]}`, owner.ID)},
		{"/api/settings/update", `{"key":"random_graph","value":true}`},
	} {
		response := performAppRequest(t, handler, http.MethodPost, item.path, item.body, admin)
		if response.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", item.path, response.Code, response.Body)
		}
	}
	graph := performAppRequest(t, handler, http.MethodGet, "/api/settings/randomGraph", "", admin)
	if graph.Code != http.StatusOK || !strings.Contains(graph.Body.String(), fmt.Sprintf(`"user_ids":[%d]`, owner.ID)) {
		t.Fatalf("random graph settings: %d %s", graph.Code, graph.Body)
	}
	random := performAppRequest(t, handler, http.MethodGet, "/api/images/random?limit=2", "", nil)
	if random.Code != http.StatusOK || !strings.Contains(random.Body.String(), regularImage.URL) || strings.Contains(random.Body.String(), adminImage.URL) {
		t.Fatalf("random image scope: %d %s", random.Code, random.Body)
	}
	file := performAppRequest(t, handler, http.MethodGet, "/api/images/random?model=image", "", nil)
	if file.Code != http.StatusOK || !strings.HasPrefix(file.Header().Get("Content-Type"), "image/") || !strings.Contains(file.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("random image delivery: %d %v", file.Code, file.Header())
	}
	client.Image.UpdateOneID(regularImage.ID).SetDeleting(true).ExecX(ctx)
	if response := performAppRequest(t, handler, http.MethodGet, "/api/images/random", "", nil); response.Code != http.StatusNotFound {
		t.Fatalf("deleting image remained in random scope: %d %s", response.Code, response.Body)
	}
}

func verifyContractRoutes(t *testing.T, engine *gin.Engine) {
	t.Helper()
	contents, err := os.ReadFile("../../docs/contracts/oneimg-b8e7b39.md")
	if err != nil {
		t.Fatal(err)
	}
	rows := regexp.MustCompile("(?m)^\\| (GET|POST|PUT|DELETE) \\| " + "`" + "(/api/[^ `]+)" + "`")
	matches := rows.FindAllStringSubmatch(string(contents), -1)
	if len(matches) != 79 {
		t.Fatalf("registered contract table contains %d routes, want 79", len(matches))
	}
	registered := make(map[string]bool)
	for _, route := range engine.Routes() {
		registered[route.Method+" "+route.Path] = true
	}
	for _, row := range matches {
		key := row[1] + " " + row[2]
		if !registered[key] {
			t.Errorf("documented route is missing: %s", key)
		}
	}
}
