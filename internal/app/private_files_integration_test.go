//go:build integration

package app

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"oneimg/ent/fileshare"
	"oneimg/internal/platform/config"
)

func TestPrivateFileLibraryLifecycle(t *testing.T) {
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
	handler := application.Handler()
	admin := loginCookie(t, handler, cfg.DefaultAdminUsername, cfg.DefaultAdminPassword)

	call := func(method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		return performAppRequest(t, handler, method, path, body, cookie)
	}
	check := func(result *httptest.ResponseRecorder, expected ...int) {
		t.Helper()
		for _, status := range expected {
			if result.Code == status {
				return
			}
		}
		t.Fatalf("got %d, want %v: %s", result.Code, expected, result.Body)
	}
	createUser := func() (int, string, *http.Cookie) {
		t.Helper()
		name := "files_" + uuid.NewString()[:12]
		result := call(http.MethodPost, "/api/users/Add", fmt.Sprintf(`{"username":%q,"password":"files-test-password","role":3}`, name), admin)
		check(result, http.StatusOK)
		var created struct{ Data struct{ ID int } }
		if err := json.Unmarshal(result.Body.Bytes(), &created); err != nil || created.Data.ID < 2 {
			t.Fatalf("created user: %s", result.Body)
		}
		t.Cleanup(func() { _ = application.entClient.User.DeleteOneID(created.Data.ID).Exec(context.Background()) })
		return created.Data.ID, name, loginCookie(t, handler, name, "files-test-password")
	}
	// Register account cleanup after Close so the database is still open.
	ownerID, name, owner := createUser()
	_, _, other := createUser()
	payload := []byte("%PDF-1.7\nTest private attachment content\n%%EOF\n")
	upload := func(filename string, data []byte, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, err := form.CreateFormFile("file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := form.WriteField("bucket_id", "1"); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/files", &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		req.AddCookie(cookie)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response
	}

	check(call(http.MethodGet, "/api/files", "", nil), http.StatusUnauthorized)
	check(upload("说明.pdf", payload, owner), http.StatusForbidden)
	check(call(http.MethodPost, fmt.Sprintf("/api/users/updatePermission/%d", ownerID), `{"codes":["file:upload"]}`, admin), http.StatusOK)
	owner = loginCookie(t, handler, name, "files-test-password")
	settings := call(http.MethodGet, "/api/files/config", "", owner)
	check(settings, http.StatusOK)
	if !strings.Contains(settings.Body.String(), `"can_upload":true`) {
		t.Fatalf("upload permission missing: %s", settings.Body)
	}
	check(upload("wrong.pdf", []byte("ordinary text"), owner), http.StatusBadRequest, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity)
	check(call(http.MethodPost, fmt.Sprintf("/api/users/quota/%d", ownerID), `{"quota_bytes":1}`, admin), http.StatusOK)
	owner = loginCookie(t, handler, name, "files-test-password")
	check(upload("说明.pdf", payload, owner), http.StatusForbidden, http.StatusConflict, http.StatusUnprocessableEntity)
	check(call(http.MethodPost, fmt.Sprintf("/api/users/quota/%d", ownerID), `{"quota_bytes":0}`, admin), http.StatusOK)
	owner = loginCookie(t, handler, name, "files-test-password")
	result := upload("说明.pdf", payload, owner)
	check(result, http.StatusOK, http.StatusCreated)
	var file struct {
		Data struct {
			ID       int
			Filename string
			MIME     string `json:"mime_type"`
		}
	}
	if err := json.Unmarshal(result.Body.Bytes(), &file); err != nil || file.Data.ID < 1 || file.Data.Filename != "说明.pdf" || file.Data.MIME != "application/pdf" {
		t.Fatalf("unexpected upload data: %s", result.Body)
	}
	path := fmt.Sprintf("/api/files/%d", file.Data.ID)
	defer call(http.MethodDelete, path, "", owner)
	check(call(http.MethodGet, path+"/download", "", nil), http.StatusUnauthorized)
	check(call(http.MethodGet, path+"/download", "", other), http.StatusNotFound)
	check(call(http.MethodGet, path+"/download", "", admin), http.StatusNotFound)
	check(call(http.MethodPost, path+"/shares", `{"expires_in":3600}`, other), http.StatusNotFound)
	list := call(http.MethodGet, "/api/files", "", other)
	check(list, http.StatusOK)
	if !strings.Contains(list.Body.String(), `"total":0`) {
		t.Fatalf("another account can list private files: %s", list.Body)
	}
	assertDownload := func(response *httptest.ResponseRecorder) {
		t.Helper()
		check(response, http.StatusOK)
		disposition, params, err := mime.ParseMediaType(response.Header().Get("Content-Disposition"))
		if err != nil || disposition != "attachment" || params["filename"] != "说明.pdf" ||
			!strings.Contains(response.Header().Get("Cache-Control"), "no-store") ||
			response.Header().Get("X-Content-Type-Options") != "nosniff" || !bytes.Equal(response.Body.Bytes(), payload) {
			t.Fatalf("invalid download headers or attachment: %v", response.Header())
		}
	}
	assertDownload(call(http.MethodGet, path+"/download", "", owner))
	createShare := func() (int, string) {
		t.Helper()
		response := call(http.MethodPost, path+"/shares", `{"expires_in":3600}`, owner)
		check(response, http.StatusOK, http.StatusCreated)
		var share struct {
			Data struct {
				ID  int
				URL string
			}
		}
		if err := json.Unmarshal(response.Body.Bytes(), &share); err != nil || share.Data.ID < 1 || !strings.HasPrefix(share.Data.URL, "/api/file-shares?token=") {
			t.Fatalf("create share: %s", response.Body)
		}
		return share.Data.ID, share.Data.URL
	}
	shareID, shareURL := createShare()
	assertDownload(call(http.MethodGet, shareURL, "", nil))
	rangeRequest := httptest.NewRequest(http.MethodGet, shareURL, nil)
	rangeRequest.Header.Set("Range", "bytes=2-7")
	rangeResponse := httptest.NewRecorder()
	handler.ServeHTTP(rangeResponse, rangeRequest)
	if rangeResponse.Code != http.StatusPartialContent ||
		rangeResponse.Header().Get("Content-Range") != fmt.Sprintf("bytes 2-7/%d", len(payload)) ||
		!bytes.Equal(rangeResponse.Body.Bytes(), payload[2:8]) {
		t.Fatalf("share range = %d %s %q", rangeResponse.Code, rangeResponse.Header().Get("Content-Range"), rangeResponse.Body.Bytes())
	}
	parsed, err := url.Parse(shareURL)
	if err != nil {
		t.Fatal(err)
	}
	shares := call(http.MethodGet, path+"/shares", "", owner)
	check(shares, http.StatusOK)
	if token := parsed.Query().Get("token"); token == "" || strings.Contains(shares.Body.String(), token) {
		t.Fatal("share listing exposed the raw token")
	}
	check(call(http.MethodDelete, fmt.Sprintf("%s/shares/%d", path, shareID), "", owner), http.StatusOK, http.StatusNoContent)
	check(call(http.MethodGet, shareURL, "", nil), http.StatusNotFound, http.StatusGone)
	shareID, shareURL = createShare()
	// Expire this fixture in PostgreSQL to test the actual policy without sleeping.
	if _, err := application.entClient.FileShare.Delete().Where(fileshare.IDEQ(shareID)).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := application.entClient.FileShare.Create().SetFileID(file.Data.ID).SetTokenHash(shareTokenHash(shareURL)).
		SetExpiresAt(time.Now().Add(-time.Minute)).Exec(t.Context()); err != nil {
		t.Fatal(err)
	}
	check(call(http.MethodGet, shareURL, "", nil), http.StatusNotFound, http.StatusGone)
	_, shareURL = createShare()
	check(call(http.MethodDelete, path, "", owner), http.StatusOK, http.StatusNoContent)
	check(call(http.MethodGet, shareURL, "", nil), http.StatusNotFound, http.StatusGone)

	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	entry, err := writer.Create("document.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("ZIP fixture")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	video := []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'}
	for _, item := range []struct {
		name string
		data []byte
	}{
		{"docs.zip", archive.Bytes()},
		{"sample.mp4", video},
	} {
		result := upload(item.name, item.data, owner)
		check(result, http.StatusOK, http.StatusCreated)
		if err := json.Unmarshal(result.Body.Bytes(), &file); err != nil {
			t.Fatal(err)
		}
		check(call(http.MethodDelete, fmt.Sprintf("/api/files/%d", file.Data.ID), "", owner), http.StatusOK, http.StatusNoContent)
	}

	current := call(http.MethodGet, "/api/files/config", "", owner)
	check(current, http.StatusOK)
	var policy struct {
		Data struct {
			AllowedTypes []string `json:"allowed_types"`
		}
	}
	if err := json.Unmarshal(current.Body.Bytes(), &policy); err != nil {
		t.Fatal(err)
	}
	setFileTypes := func(types string) {
		t.Helper()
		body := fmt.Sprintf(`{"changes":{"file_upload_allowed_types":%q}}`, types)
		check(call(http.MethodPost, "/api/settings/update", body, admin), http.StatusOK)
	}
	defer setFileTypes(strings.Join(policy.Data.AllowedTypes, ","))
	setFileTypes("text/markdown")
	markdown := []byte("# 项目说明\n\n- Markdown 附件\n")
	check(upload("说明.txt", markdown, owner), http.StatusBadRequest)
	check(upload("伪装.md", payload, owner), http.StatusBadRequest)
	result = upload("说明.MD", markdown, owner)
	check(result, http.StatusOK, http.StatusCreated)
	if err := json.Unmarshal(result.Body.Bytes(), &file); err != nil || file.Data.Filename != "说明.MD" || file.Data.MIME != "text/markdown" {
		t.Fatalf("unexpected Markdown upload data: %s", result.Body)
	}
	markdownPath := fmt.Sprintf("/api/files/%d", file.Data.ID)
	defer call(http.MethodDelete, markdownPath, "", owner)
	download := call(http.MethodGet, markdownPath+"/download", "", owner)
	check(download, http.StatusOK)
	disposition, params, err := mime.ParseMediaType(download.Header().Get("Content-Disposition"))
	if err != nil || disposition != "attachment" || params["filename"] != "说明.MD" || !bytes.Equal(download.Body.Bytes(), markdown) {
		t.Fatalf("invalid Markdown download: %v", download.Header())
	}

	setFileTypes("text/plain")
	result = upload("兼容.markdown", markdown, owner)
	check(result, http.StatusOK, http.StatusCreated)
	if err := json.Unmarshal(result.Body.Bytes(), &file); err != nil || file.Data.MIME != "text/markdown" {
		t.Fatalf("unexpected .markdown upload data: %s", result.Body)
	}
	check(call(http.MethodDelete, fmt.Sprintf("/api/files/%d", file.Data.ID), "", owner), http.StatusOK, http.StatusNoContent)
}

func shareTokenHash(link string) string {
	parsed, _ := url.Parse(link)
	digest := sha256.Sum256([]byte(parsed.Query().Get("token")))
	return hex.EncodeToString(digest[:])
}
