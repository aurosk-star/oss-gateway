//go:build integration

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	cryptoadapter "oneimg/internal/adapter/crypto"
	"oneimg/internal/adapter/media"
	"oneimg/internal/adapter/storage"
	controller "oneimg/internal/controller/http"
	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
	"oneimg/internal/repository"
	entrepository "oneimg/internal/repository/ent"
	"oneimg/internal/service"
)

func TestLocalImageLifecycle(t *testing.T) {
	t.Setenv("LOCAL_STORAGE_ROOT", t.TempDir())
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	app, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	handler := app.Handler()
	cookie := loginCookie(t, handler, cfg.DefaultAdminUsername, cfg.DefaultAdminPassword)
	configResult := performAppRequest(t, handler, http.MethodGet, "/api/uploadConfig", "", cookie)
	if configResult.Code != http.StatusOK {
		t.Fatalf("upload policy: %d %s", configResult.Code, configResult.Body)
	}

	upload := uploadTestPNG(t, handler, cookie)
	for _, variant := range []string{upload.URL, upload.Thumbnail} {
		for _, tc := range []struct {
			method, byteRange string
			status            int
		}{
			{http.MethodGet, "", 200}, {http.MethodHead, "", 200},
			{http.MethodGet, "bytes=0-3", 206}, {http.MethodGet, "bytes=999999-1000000", 416},
			{http.MethodPost, "", 405},
		} {
			request := httptest.NewRequest(tc.method, variant, nil)
			if tc.byteRange != "" {
				request.Header.Set("Range", tc.byteRange)
			}
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != tc.status {
				t.Fatalf("%s %s: got %d want %d", tc.method, variant, response.Code, tc.status)
			}
			if tc.status == 405 && response.Header().Get("Allow") != "GET, HEAD" {
				t.Fatalf("Allow header: %q", response.Header().Get("Allow"))
			}
			if tc.method == http.MethodHead && response.Body.Len() != 0 || tc.status == 206 && response.Body.Len() != 4 {
				t.Fatalf("unexpected response length: %d", response.Body.Len())
			}
		}
	}
	data, _ := json.Marshal(map[string][]int{"ids": {upload.ID}})
	for range 2 {
		result := performAppRequest(t, handler, http.MethodPost, "/api/images/batch-delete", string(data), cookie)
		if result.Code != http.StatusOK || !bytes.Contains(result.Body.Bytes(), []byte(`"deleted_count":1`)) {
			t.Fatalf("delete: %d %s", result.Code, result.Body)
		}
	}
	gone := performAppRequest(t, handler, http.MethodGet, upload.URL, "", nil)
	if gone.Code != http.StatusNotFound || !json.Valid(gone.Body.Bytes()) {
		t.Fatalf("missing image: %d %s", gone.Code, gone.Body)
	}
}

func TestImageUploadCompatibility(t *testing.T) {
	const origin = "https://images.example.test:8443"
	t.Setenv("LOCAL_STORAGE_ROOT", t.TempDir())
	t.Setenv("APP_URLS", origin+",https://alias.example.test")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	app, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	handler := app.Handler()
	cookie := loginCookie(t, handler, cfg.DefaultAdminUsername, cfg.DefaultAdminPassword)
	settings := entrepository.NewAuthSettingsRepository(app.entClient)
	initial, err := settings.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Update(ctx, func(cfg *domain.AuthSettings) error {
		cfg.StartAPI = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	defer settings.Update(ctx, func(cfg *domain.AuthSettings) error {
		cfg.StartAPI = initial.StartAPI
		return nil
	})
	issued := performAppRequest(t, handler, http.MethodPost, "/api/settings/regenerate", "", cookie)
	var credential struct {
		Data struct {
			Token string `json:"api_token"`
		}
	}
	if err := json.Unmarshal(issued.Body.Bytes(), &credential); issued.Code != http.StatusOK || err != nil || credential.Data.Token == "" {
		t.Fatalf("issue credential: %d, %v", issued.Code, err)
	}
	fixture := testPNG(t)
	verifyImage := func(t *testing.T, image testUpload) {
		t.Helper()
		t.Cleanup(func() {
			result := performAppRequest(t, handler, http.MethodDelete, fmt.Sprintf("/api/images/%d", image.ID), "", cookie)
			if result.Code != http.StatusOK {
				t.Errorf("delete fixture: %d %s", result.Code, result.Body)
			}
		})
		if !strings.HasPrefix(image.URL, "/uploads/") || image.AbsoluteURL != origin+image.URL {
			t.Errorf("upload URLs: relative %q, absolute %q", image.URL, image.AbsoluteURL)
		}
		get := performAppRequest(t, handler, http.MethodGet, image.URL, "", nil)
		if get.Code != http.StatusOK || !strings.HasPrefix(get.Header().Get("Content-Type"), "image/") {
			t.Errorf("read uploaded image: %d %s", get.Code, get.Header().Get("Content-Type"))
		}
	}
	for _, tc := range []struct{ path, field string }{
		{"/api/upload", "file"},
		{"/api/upload/images", "file[]"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			part, err := form.CreateFormFile(tc.field, "example.png")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(fixture); err != nil {
				t.Fatal(err)
			}
			if err := form.Close(); err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPost, "http://ignored.example.test"+tc.path, &body)
			request.Header.Set("Content-Type", form.FormDataContentType())
			request.Header.Set("Authorization", "Bearer "+credential.Data.Token)
			request.Header.Set("X-Forwarded-Host", "ignored-forwarded.example.test")
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			var result struct {
				Data struct{ Files []testUpload }
			}
			if err := json.Unmarshal(response.Body.Bytes(), &result); response.Code != http.StatusOK || err != nil || len(result.Data.Files) != 1 {
				t.Fatalf("upload: %d %s", response.Code, response.Body)
			}
			verifyImage(t, result.Data.Files[0])
		})
	}

	// Run the same URL import handler with a deterministic image download.
	tag := app.entClient.Tag.Create().SetName("picgo").SaveX(ctx)
	defer app.entClient.Tag.DeleteOneID(tag.ID).Exec(ctx)
	fetches := 0
	fetch := func(context.Context, string, int64) ([]byte, string, error) {
		fetches++
		return fixture, "example.png", nil
	}
	images := service.NewLocalImages(entrepository.NewLocalImages(app.entClient), settings, app.objects, time.Now)
	remoteUpload := gin.New()
	endpoint := controller.NewLocalImageController(images, cfg.AppURL, fetch)
	endpoint.Register(remoteUpload, remoteUpload.Group("/api"), func(string) gin.HandlerFunc {
		return func(c *gin.Context) {
			c.Set(controller.PrincipalContextKey, domain.Principal{
				UserID: domain.SuperAdminID, Username: cfg.DefaultAdminUsername, Role: domain.RoleAdmin,
			})
		}
	})
	for _, ids := range []string{
		fmt.Sprintf(`"tag_id":%d,"bucket_id":1`, tag.ID),
		fmt.Sprintf(`"tag_id":"%d","bucket_id":"1"`, tag.ID),
		`"tag_id":null,"bucket_id":""`,
	} {
		t.Run(ids, func(t *testing.T) {
			payload := `{"url":"https://example.test/image.png",` + ids + "}"
			response := performAppRequest(t, remoteUpload, http.MethodPost, "/api/images/url", payload, nil)
			var result struct {
				Data struct{ File testUpload }
			}
			if err := json.Unmarshal(response.Body.Bytes(), &result); response.Code != http.StatusOK || err != nil {
				t.Fatalf("import: %d %s", response.Code, response.Body)
			}
			verifyImage(t, result.Data.File)
			labels := app.entClient.Image.GetX(ctx, result.Data.File.ID).QueryTags().IDsX(ctx)
			if strings.Contains(ids, "null") {
				if len(labels) != 0 {
					t.Errorf("labels for optional tag = %v", labels)
				}
			} else if len(labels) != 1 || labels[0] != tag.ID {
				t.Errorf("labels = %v, want [%d]", labels, tag.ID)
			}
		})
	}
	for _, ids := range []string{
		`"tag_id":true`, `"tag_id":1.5`, `"tag_id":-1`, `"tag_id":99999`,
		`"bucket_id":0`, `"bucket_id":1e0`, `"bucket_id":9999999999999999999999`,
	} {
		response := performAppRequest(t, remoteUpload, http.MethodPost, "/api/images/url", `{"url":"https://example.test/image.png",`+ids+"}", nil)
		if response.Code != http.StatusBadRequest || strings.Contains(response.Body.String(), "absolute_url") {
			t.Errorf("import with %s: %d %s", ids, response.Code, response.Body)
		}
	}
	if fetches != 3 {
		t.Errorf("image downloads = %d, want exactly three valid imports", fetches)
	}
}

func TestSingleStorageRemoteUpload(t *testing.T) {
	t.Setenv("LOCAL_STORAGE_ROOT", t.TempDir())
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	objects := make(map[string][]byte)
	rejectThumbnail := false
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch req.Method {
		case "MKCOL":
			w.WriteHeader(http.StatusCreated)
		case http.MethodPut:
			if rejectThumbnail && strings.Contains(req.URL.Path, "/thumbnails/") {
				http.Error(w, "thumbnail write failed", http.StatusServiceUnavailable)
				return
			}
			data, err := io.ReadAll(req.Body)
			if err != nil {
				http.Error(w, "write failed", http.StatusBadRequest)
				return
			}
			objects[req.URL.Path] = data
			w.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			data, ok := objects[req.URL.Path]
			if !ok {
				http.NotFound(w, req)
				return
			}
			_, _ = w.Write(data)
		case http.MethodDelete:
			delete(objects, req.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer remote.Close()
	cfg.StoragePrivateEndpoints = strings.TrimPrefix(remote.URL, "http://")
	ctx := t.Context()
	app, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	raw, err := json.Marshal(storage.Config{Type: "webdav", Endpoint: remote.URL, Username: "test", Password: "test"})
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := cryptoadapter.NewAESGCMCipher(cfg.ConfigSecret).Encrypt(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	bucket := app.entClient.StorageBucket.Create().SetName("webdav upload test").SetType("webdav").
		SetCapacity(1 << 20).SetConfigCiphertext(encrypted).SaveX(ctx)
	defer app.entClient.StorageBucket.DeleteOneID(bucket.ID).Exec(ctx)
	if _, err := entrepository.NewAuthSettingsRepository(app.entClient).Get(ctx); err != nil {
		t.Fatal(err)
	}
	settings := app.entClient.AuthSetting.GetX(ctx, 1)
	defer app.entClient.AuthSetting.UpdateOneID(1).SetMultiStorageSync(settings.MultiStorageSync).
		SetDefaultStorageID(settings.DefaultStorageID).SetEncryptedStorage(settings.EncryptedStorage).Exec(ctx)
	app.entClient.AuthSetting.UpdateOneID(1).SetMultiStorageSync(false).SetDefaultStorageID(bucket.ID).SetEncryptedStorage(true).ExecX(ctx)

	handler := app.Handler()
	cookie := loginCookie(t, handler, cfg.DefaultAdminUsername, cfg.DefaultAdminPassword)
	response := performAppRequest(t, handler, http.MethodGet, "/api/uploadConfig", "", cookie)
	var policy struct {
		Data struct {
			Default int `json:"default_bucket"`
		}
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &policy) != nil || policy.Data.Default != bucket.ID {
		t.Fatalf("upload config: %d %s", response.Code, response.Body)
	}
	mu.Lock()
	rejectThumbnail = true
	mu.Unlock()
	failed := requestTestPNG(t, handler, cookie)
	if failed.Code != http.StatusBadRequest {
		t.Fatalf("remote write failure: %d %s", failed.Code, failed.Body)
	}
	mu.Lock()
	remaining := len(objects)
	rejectThumbnail = false
	mu.Unlock()
	if state := app.entClient.StorageBucket.GetX(ctx, bucket.ID); state.Reserved != 0 || state.Usage != 0 || remaining != 0 {
		t.Fatalf("failed upload left reserved=%d used=%d objects=%d", state.Reserved, state.Usage, remaining)
	}
	uploaded := uploadTestPNG(t, handler, cookie)
	defer app.entClient.Image.DeleteOneID(uploaded.ID).Exec(ctx)
	image := app.entClient.Image.GetX(ctx, uploaded.ID)
	if image.BucketID != bucket.ID {
		t.Fatalf("image bucket = %d, want %d", image.BucketID, bucket.ID)
	}
	for _, publicURL := range []string{uploaded.URL, uploaded.Thumbnail} {
		read := performAppRequest(t, handler, http.MethodGet, publicURL, "", nil)
		if read.Code != http.StatusOK || !strings.HasPrefix(read.Header().Get("Content-Type"), "image/") {
			t.Fatalf("read %q: HTTP %d", publicURL, read.Code)
		}
	}
	mu.Lock()
	sum := 0
	for _, data := range objects {
		sum += len(data)
	}
	mu.Unlock()
	state := app.entClient.StorageBucket.GetX(ctx, bucket.ID)
	if state.Reserved != 0 || state.Usage != int64(sum) || state.Usage <= image.FileSize+image.ThumbnailSize {
		t.Fatalf("expected logical image sizes and physical ciphertext usage, usage=%d reserved=%d remote=%d", state.Usage, state.Reserved, sum)
	}
	app.entClient.StorageBucket.UpdateOneID(bucket.ID).SetDisabled(true).ExecX(ctx)
	unavailable := performAppRequest(t, handler, http.MethodGet, uploaded.URL, "", nil)
	if unavailable.Code == http.StatusOK {
		t.Fatal("disabled bucket still served the image")
	}
	data, err := json.Marshal(map[string][]int{"ids": {uploaded.ID}})
	if err != nil {
		t.Fatal(err)
	}
	deleted := performAppRequest(t, handler, http.MethodPost, "/api/images/batch-delete", string(data), cookie)
	if deleted.Code != http.StatusOK || !bytes.Contains(deleted.Body.Bytes(), []byte(`"deleted_count":1`)) {
		t.Fatalf("delete: %d %s", deleted.Code, deleted.Body)
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		remaining := len(objects)
		mu.Unlock()
		if remaining == 0 && app.entClient.StorageBucket.GetX(ctx, bucket.ID).Usage == 0 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("disabled bucket artifacts or usage remained after background deletion")
}

type testUpload struct {
	ID          int
	URL         string
	AbsoluteURL string `json:"absolute_url"`
	Thumbnail   string `json:"thumbnail_url"`
}

func uploadTestPNG(t *testing.T, handler http.Handler, cookie *http.Cookie) testUpload {
	t.Helper()
	response := requestTestPNG(t, handler, cookie)
	var result struct {
		Data struct{ Files []testUpload }
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &result) != nil || len(result.Data.Files) != 1 {
		t.Fatalf("upload: %d %s", response.Code, response.Body)
	}
	return result.Data.Files[0]
}
func requestTestPNG(t *testing.T, handler http.Handler, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("images[]", "example.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(testPNG(t)); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/upload/images", &body)
	request.Header.Set("Content-Type", form.FormDataContentType())
	request.AddCookie(cookie)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	var data bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(2, 2, color.White)
	if err := png.Encode(&data, img); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

type interruptedObjects struct {
	service.LocalObjects
	key string
}

func (o interruptedObjects) Delete(ctx context.Context, key string) error {
	if key == o.key {
		return errors.New("simulated thumbnail deletion interruption")
	}
	return o.LocalObjects.Delete(ctx, key)
}

func TestLocalImageQuotaAndRecovery(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	t.Setenv("LOCAL_STORAGE_ROOT", root)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	app, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	repo := entrepository.NewLocalImages(app.entClient)
	settings := entrepository.NewAuthSettingsRepository(app.entClient)
	user, err := app.entClient.User.Create().SetUsername("quota-test-" + filepath.Base(root)).SetPasswordHash("unused").Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer app.entClient.User.DeleteOne(user).Exec(ctx)
	actor := domain.Principal{UserID: user.ID, Username: user.Username, Role: domain.RoleUser}
	images := service.NewLocalImages(repo, settings, app.objects, time.Now)
	policy, err := images.UploadPolicy(ctx, actor)
	if err != nil {
		t.Fatal(err)
	}
	initialUsage, err := app.entClient.StorageBucket.Get(ctx, policy.Default)
	if err != nil {
		t.Fatal(err)
	}
	png := testPNG(t)
	processed, err := media.Process(ctx, bytes.NewReader(png), media.Options{
		MaxBytes: policy.Settings.MaxFileSize, AllowedTypes: policy.Settings.AllowedTypes,
		ConvertWebP: policy.Settings.SaveWebP, Thumbnail: policy.Settings.Thumbnail,
	})
	if err != nil {
		t.Fatal(err)
	}
	quota := int64(len(processed.Data)) + 64
	originalSettings := policy.Settings
	setPolicy := func(quota int64) {
		t.Helper()
		if err := settings.Update(ctx, func(cfg *domain.AuthSettings) error {
			cfg.DefaultUserQuota = quota
			cfg.EncryptedStorage = true
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		if err := settings.Update(ctx, func(cfg *domain.AuthSettings) error {
			cfg.DefaultUserQuota = originalSettings.DefaultUserQuota
			cfg.EncryptedStorage = originalSettings.EncryptedStorage
			return nil
		}); err != nil {
			t.Error(err)
		}
	}()
	setPolicy(quota)
	policy.Settings.EncryptedStorage = true

	type outcome struct {
		file domain.LocalImage
		err  error
	}
	results := make(chan outcome, 2)
	for range 2 {
		go func() {
			file, err := images.Upload(ctx, actor, policy, policy.Default, 0, nil, "test.png", "image/png", bytes.NewReader(png))
			results <- outcome{file, err}
		}()
	}
	var file domain.LocalImage
	var rejected int
	for range 2 {
		result := <-results
		if result.err == nil {
			file = result.file
		} else if errors.Is(result.err, repository.ErrImageQuota) {
			rejected++
		} else {
			t.Fatal(result.err)
		}
	}
	if file.ID == 0 || rejected != 1 || file.Size <= int64(len(processed.Data)) || file.ThumbnailKey == "" {
		t.Fatalf("quota or encrypted size mismatch: id=%d rejected=%d size=%d thumbnail=%q", file.ID, rejected, file.Size, file.ThumbnailKey)
	}
	assertStoreFiles(t, root, 2)
	bucket, err := app.entClient.StorageBucket.Get(ctx, policy.Default)
	if err != nil || bucket.Usage != initialUsage.Usage+file.Size+file.ThumbnailSize {
		t.Fatalf("physical quota: got %+v, %v", bucket, err)
	}
	response := performAppRequest(t, app.Handler(), http.MethodGet, file.URL, "", nil)
	if response.Code != 200 || !bytes.Equal(response.Body.Bytes(), processed.Data) {
		t.Fatalf("encrypted public delivery: %d", response.Code)
	}

	outsider := domain.Principal{UserID: user.ID + 1, Role: domain.RoleUser}
	if err := images.Delete(ctx, outsider, file.ID); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("cross-account deletion: %v", err)
	}
	interrupted := service.NewLocalImages(repo, settings, interruptedObjects{LocalObjects: app.objects, key: file.ThumbnailKey}, time.Now)
	if err := interrupted.Delete(ctx, actor, file.ID); !domain.IsKind(err, domain.KindUnavailable) {
		t.Fatalf("interrupted deletion: %v", err)
	}
	response = performAppRequest(t, app.Handler(), http.MethodGet, file.URL, "", nil)
	if response.Code != http.StatusGone {
		t.Fatalf("interrupted delivery: got %d", response.Code)
	}
	assertStoreFiles(t, root, 1)
	// A new service instance resumes the committed deletion after the original
	// was removed. Two retries must release the bucket usage only once.
	errorsByRetry := make(chan error, 2)
	for range 2 {
		go func() { errorsByRetry <- images.Delete(ctx, actor, file.ID) }()
	}
	for range 2 {
		if err := <-errorsByRetry; err != nil && !domain.IsKind(err, domain.KindNotFound) {
			t.Fatal(err)
		}
	}
	assertStoreFiles(t, root, 0)
	bucket, err = app.entClient.StorageBucket.Get(ctx, policy.Default)
	if err != nil || bucket.Usage != initialUsage.Usage {
		t.Fatalf("remaining usage: got %+v, %v", bucket, err)
	}

	// With a one-byte site default, the explicit unlimited user override wins.
	setPolicy(1)
	if err := app.entClient.User.UpdateOne(user).SetQuotaBytes(0).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	_, err = images.Upload(ctx, actor, policy, policy.Default, 0, []int{2147483647}, "test.png", "image/png", bytes.NewReader(png))
	if err == nil || errors.Is(err, repository.ErrImageQuota) {
		t.Fatalf("expected a database foreign key rejection after file writes, got %v", err)
	}
	assertStoreFiles(t, root, 0)
	file, err = images.Upload(ctx, actor, policy, policy.Default, 0, nil, "test.png", "image/png", bytes.NewReader(png))
	if err != nil {
		t.Fatal(err)
	}
	if err := images.Delete(ctx, actor, file.ID); err != nil {
		t.Fatal(err)
	}
}

func assertStoreFiles(t *testing.T, root string, expected int) {
	t.Helper()
	count := 0
	if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			count++
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if count != expected {
		t.Fatalf("storage contains %d files, want %d", count, expected)
	}
}

func TestRecoverUnpublishedFiles(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	t.Setenv("LOCAL_STORAGE_ROOT", root)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	app, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	app.cancelRecovery()
	<-app.recoveryDone
	repo := entrepository.NewLocalImages(app.entClient)
	now := time.Now()
	id := uuid.NewString()
	upload := repository.PendingLocalUpload{
		ID: id, Key: "uploads/" + id + ".png", ThumbnailKey: "uploads/" + id + "-thumb.png",
		ExpiresAt: now.Add(-time.Minute),
	}
	if err := repo.TrackUpload(ctx, upload); err != nil {
		t.Fatal(err)
	}
	defer repo.ForgetUpload(ctx, id)
	data := testPNG(t)
	for _, key := range []string{upload.Key, upload.ThumbnailKey} {
		if _, err := app.objects.Put(ctx, key, data, true); err != nil {
			t.Fatal(err)
		}
	}
	interrupted := service.NewLocalImages(repo, nil, interruptedObjects{LocalObjects: app.objects, key: upload.ThumbnailKey}, time.Now)
	if err := interrupted.RecoverExpiredUploads(ctx); err == nil {
		t.Fatal("cleanup interruption should retain the upload journal")
	}
	if row, err := app.entClient.LocalUpload.Get(ctx, id); err != nil || !row.Expired {
		t.Fatalf("interrupted upload journal: %+v, %v", row, err)
	}
	assertStoreFiles(t, root, 1)
	recovery := service.NewLocalImages(repo, nil, app.objects, time.Now)
	if err := recovery.RecoverExpiredUploads(ctx); err != nil {
		t.Fatal(err)
	}
	assertStoreFiles(t, root, 0)
	rows, err := repo.ExpiredUploads(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == upload.ID {
			t.Fatal("journal should be cleared after successful recovery")
		}
	}
}
