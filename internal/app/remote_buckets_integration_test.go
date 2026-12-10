//go:build integration

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	sdk "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/google/uuid"
	"golang.org/x/net/webdav"

	"oneimg/ent/privatefile"
	cryptoadapter "oneimg/internal/adapter/crypto"
	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
	entrepository "oneimg/internal/repository/ent"
	"oneimg/internal/service"
)

func TestRemoteS3BucketLifecycle(t *testing.T) {
	dav := httptest.NewServer(&webdav.Handler{FileSystem: webdav.Dir(t.TempDir()), LockSystem: webdav.NewMemLS()})
	defer dav.Close()
	telegram := &testBotAPI{messages: make(map[int][]byte)}
	botServer := httptest.NewServer(http.HandlerFunc(telegram.serveHTTP))
	defer botServer.Close()

	ftp := os.Getenv("OSS_GATEWAY_TEST_FTP_ENDPOINT")
	privateEndpoints := []string{strings.TrimPrefix(dav.URL, "http://"), strings.TrimPrefix(botServer.URL, "http://")}
	if ftp != "" {
		privateEndpoints = append(privateEndpoints, ftp)
	}
	t.Setenv("STORAGE_PRIVATE_ENDPOINTS", strings.Join(privateEndpoints, ","))
	t.Setenv("S3_LISTEN_ADDR", "127.0.0.1:19000")
	t.Setenv("LOCAL_STORAGE_ROOT", t.TempDir())
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	app, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if app != nil {
			_ = app.Close()
		}
	}()
	handler := app.Handler()
	admin := loginCookie(t, handler, cfg.DefaultAdminUsername, cfg.DefaultAdminPassword)
	ctx := t.Context()
	settings := entrepository.NewAuthSettingsRepository(app.entClient)
	original, err := settings.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Update(ctx, func(settings *domain.AuthSettings) error {
		settings.FileUploadAllowedTypes = "*"
		settings.FileUploadMaxSize = domain.MaxFileUploadSize
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if app == nil {
			return
		}
		_ = entrepository.NewAuthSettingsRepository(app.entClient).Update(ctx, func(settings *domain.AuthSettings) error {
			settings.FileUploadAllowedTypes = original.FileUploadAllowedTypes
			settings.FileUploadMaxSize = original.FileUploadMaxSize
			return nil
		})
	}()

	for _, backend := range []storage.Config{
		{Type: "webdav", Endpoint: dav.URL, Username: "test", Password: "test"},
		{Type: "ftp", Endpoint: ftp, Username: "test", Password: "test"},
		{Type: "telegram", Endpoint: botServer.URL, Token: "test", ChatID: "@testchannel"},
	} {
		t.Run(backend.Type, func(t *testing.T) {
			if backend.Endpoint == "" {
				t.Skip("set OSS_GATEWAY_TEST_FTP_ENDPOINT to a writable FTP server with test/test credentials")
			}
			name := backend.Type + "-" + uuid.NewString()
			raw, err := json.Marshal(backend)
			if err != nil {
				t.Fatal(err)
			}
			encrypted, err := cryptoadapter.NewAESGCMCipher(cfg.ConfigSecret).Encrypt(string(raw))
			if err != nil {
				t.Fatal(err)
			}
			source := app.entClient.StorageBucket.Create().SetName(name).SetType(backend.Type).
				SetConfigCiphertext(encrypted).SaveX(ctx)
			defer func() {
				if app == nil {
					return
				}
				if err := entrepository.NewStorageBucketRepository(app.entClient).Delete(ctx, source.ID); err != nil {
					t.Error(err)
				}
			}()

			var candidates []struct{ ID int }
			readRemoteResponse(t, performAppRequest(t, handler, http.MethodGet, "/api/s3/bucket-sources", "", admin),
				http.StatusOK, &candidates)
			if !slices.ContainsFunc(candidates, func(item struct{ ID int }) bool { return item.ID == source.ID }) {
				t.Fatal("storage missing from the management interface candidates")
			}
			var bucket domain.S3Bucket
			readRemoteResponse(t, performAppRequest(t, handler, http.MethodPost, "/api/s3/buckets",
				fmt.Sprintf(`{"name":%q,"storage_bucket_id":%d}`, name, source.ID), admin), http.StatusOK, &bucket)
			bucketPath := fmt.Sprintf("/api/s3/buckets/%d", bucket.ID)
			defer func() {
				if app == nil {
					return
				}
				readRemoteResponse(t, performAppRequest(t, app.Handler(), http.MethodPut, bucketPath+"/enabled",
					`{"enabled":false}`, admin), http.StatusOK, nil)
				readRemoteResponse(t, performAppRequest(t, app.Handler(), http.MethodDelete, bucketPath, "", admin), http.StatusOK, nil)
			}()
			var key struct {
				domain.S3Credential
				SecretKey string `json:"secret_key"`
			}
			readRemoteResponse(t, performAppRequest(t, handler, http.MethodPost, "/api/s3/credentials",
				fmt.Sprintf(`{"label":"remote integration","bucket_id":%d,"read":true,"write":true,"delete":true}`, bucket.ID),
				admin), http.StatusOK, &key)
			server := httptest.NewServer(app.S3Handler())
			defer server.Close()
			client := sdk.New(sdk.Options{
				Region: "us-east-1", BaseEndpoint: aws.String(server.URL), UsePathStyle: true,
				Credentials: credentials.NewStaticCredentialsProvider(key.AccessKey, key.SecretKey, ""),
			})
			object := "test/path.bin"
			upload, err := client.CreateMultipartUpload(ctx, &sdk.CreateMultipartUploadInput{Bucket: &name, Key: &object})
			if err != nil {
				t.Fatal(err)
			}
			data := bytes.Repeat([]byte("a"), 5<<20)
			if backend.Type == "telegram" {
				data = bytes.Repeat([]byte("a"), (16<<20)-128)
			}
			tail := bytes.Repeat([]byte("b"), 4096)
			var parts []types.CompletedPart
			for i, contents := range [][]byte{data, tail} {
				partNumber := int32(i + 1)
				part, err := client.UploadPart(ctx, &sdk.UploadPartInput{
					Bucket: &name, Key: &object, UploadId: upload.UploadId, PartNumber: &partNumber, Body: bytes.NewReader(contents),
				})
				if err != nil {
					t.Fatal(err)
				}
				parts = append(parts, types.CompletedPart{ETag: part.ETag, PartNumber: &partNumber})
			}
			_, err = client.CompleteMultipartUpload(ctx, &sdk.CompleteMultipartUploadInput{
				Bucket: &name, Key: &object, UploadId: upload.UploadId, MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if server != nil {
					_, _ = client.DeleteObject(ctx, &sdk.DeleteObjectInput{Bucket: &name, Key: &object})
				}
			}()
			assertRemoteObject(t, client, name, object, "", append(slices.Clone(data), tail...))
			assertRemoteObject(t, client, name, object, fmt.Sprintf("bytes=%d-%d", len(data)-4, len(data)+3), []byte("aaaabbbb"))

			var library struct{ Files []domain.PrivateFile }
			readRemoteResponse(t, performAppRequest(t, handler, http.MethodGet, "/api/files", "", admin), http.StatusOK, &library)
			index := slices.IndexFunc(library.Files, func(file domain.PrivateFile) bool { return file.S3Bucket == name && file.S3Key == object })
			if index < 0 {
				t.Fatal("object missing from private file library")
			}
			fileID := library.Files[index].ID
			var share domain.FileShare
			readRemoteResponse(t, performAppRequest(t, handler, http.MethodPost, fmt.Sprintf("/api/files/%d/shares", fileID),
				`{"expires_in":3600}`, admin), http.StatusCreated, &share)
			shared := httptest.NewRequest(http.MethodGet, share.URL, nil)
			shared.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", len(data)-4, len(data)+3))
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, shared)
			if recorder.Code != http.StatusPartialContent || recorder.Body.String() != "aaaabbbb" {
				t.Fatalf("shared range status=%d size=%d", recorder.Code, recorder.Body.Len())
			}

			if backend.Type == "telegram" {
				stored := app.entClient.PrivateFile.GetX(ctx, fileID)
				const start = (16 << 20) - (128 << 10)
				const end = (16 << 20) + 31
				want := append(slices.Clone(data[start:]), tail[:end-len(data)+1]...)
				assertRemoteObject(t, client, name, object, fmt.Sprintf("bytes=%d-%d", start, end), want)
				if len(stored.StorageParts) < 2 || stored.StorageParts[0].Metadata["chat_id"] != "-10042" || telegram.count() != len(stored.StorageParts) {
					t.Fatalf("telegram storage parts: %d references, %d messages", len(stored.StorageParts), telegram.count())
				}
			}
			replacement := []byte("replaced")
			if _, err := client.PutObject(ctx, &sdk.PutObjectInput{Bucket: &name, Key: &object, Body: bytes.NewReader(replacement)}); err != nil {
				t.Fatal(err)
			}
			assertRemoteObject(t, client, name, object, "", replacement)
			readRemoteResponse(t, performAppRequest(t, handler, http.MethodGet, share.URL, "", nil), http.StatusNotFound, nil)
			for range 2 {
				if _, err := client.DeleteObject(ctx, &sdk.DeleteObjectInput{Bucket: &name, Key: &object}); err != nil {
					t.Fatal(err)
				}
			}
			_, err = client.GetObject(ctx, &sdk.GetObjectInput{Bucket: &name, Key: &object})
			requireS3ErrorCode(t, err, "NoSuchKey")
			if backend.Type == "telegram" {
				server.Close()
				server = nil
				restart := func() *App {
					closing := app
					app = nil
					if err := closing.Close(); err != nil {
						t.Fatal(err)
					}
					started, err := New(t.Context(), cfg)
					if err != nil {
						t.Fatal(err)
					}
					app = started
					return app
				}
				testTelegramPrivateUpload(t, app, restart, admin, source.ID, telegram)
				handler = app.Handler()
			}
			if current := app.entClient.StorageBucket.GetX(ctx, source.ID); current.Usage != 0 || current.Reserved != 0 {
				t.Fatalf("storage accounting retained usage=%d reserved=%d", current.Usage, current.Reserved)
			}
		})
	}
}

func assertRemoteObject(t *testing.T, client *sdk.Client, bucket, key, byteRange string, expected []byte) {
	t.Helper()
	input := &sdk.GetObjectInput{Bucket: &bucket, Key: &key}
	if byteRange != "" {
		input.Range = &byteRange
	}
	result, err := client.GetObject(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	defer result.Body.Close()
	data, err := io.ReadAll(result.Body)
	if err != nil || !bytes.Equal(data, expected) {
		t.Fatalf("download size=%d expected=%d err=%v", len(data), len(expected), err)
	}
}

func readRemoteResponse(t *testing.T, response *httptest.ResponseRecorder, status int, target any) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("got status %d, want %d: %s", response.Code, status, response.Body)
	}
	if target != nil {
		var envelope struct{ Data json.RawMessage }
		if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(envelope.Data, target); err != nil {
			t.Fatal(err)
		}
	}
}

func testTelegramPrivateUpload(t *testing.T, app *App, restart func() *App, admin *http.Cookie, sourceID int, bot *testBotAPI) {
	t.Helper()
	data := bytes.Repeat([]byte("plain text"), (17<<20)/10)
	upload := func() *httptest.ResponseRecorder {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		if err := writer.WriteField("bucket_id", strconv.Itoa(sourceID)); err != nil {
			t.Fatal(err)
		}
		part, err := writer.CreateFormFile("file", "telegram-test.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/api/files", &body)
		r.AddCookie(admin)
		r.Header.Set("Content-Type", writer.FormDataContentType())
		response := httptest.NewRecorder()
		app.Handler().ServeHTTP(response, r)
		return response
	}
	bot.mu.Lock()
	bot.failAt = bot.sent + 2
	bot.mu.Unlock()
	if response := upload(); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("failed upstream upload returned %d", response.Code)
	}
	if n := bot.count(); n != 0 {
		t.Fatalf("partial upload left %d Telegram messages", n)
	}

	// Leave one recorded document pending when immediate deletion is unavailable.
	bot.mu.Lock()
	bot.failAt = bot.sent + 2
	bot.failDelete = true
	bot.mu.Unlock()
	if response := upload(); response.Code != http.StatusServiceUnavailable {
		t.Fatalf("interrupted upload returned %d", response.Code)
	}
	pending := app.entClient.PrivateFile.Query().Where(privatefile.BucketIDEQ(sourceID), privatefile.StatusEQ(privatefile.StatusPending)).OnlyX(t.Context())
	if len(pending.StorageParts) != 1 || bot.count() != 1 {
		t.Fatalf("interrupted upload did not retain its document reference")
	}
	bot.mu.Lock()
	bot.failDelete = false
	bot.mu.Unlock()
	var file domain.PrivateFile
	readRemoteResponse(t, upload(), http.StatusCreated, &file)
	app.cancelRecovery()
	<-app.recoveryDone
	app.entClient.PrivateFile.UpdateOneID(pending.ID).SetCleanupAfter(time.Now().Add(-time.Second)).SaveX(t.Context())
	app = restart()
	// Drive the same sweeper used at startup and wait if it already holds the lease.
	files := service.NewPrivateFiles(entrepository.NewPrivateFiles(app.entClient), nil, app.objects, app.storage, nil, time.Now)
	wait, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for app.entClient.PrivateFile.Query().Where(privatefile.IDEQ(pending.ID)).ExistX(wait) {
		if err := files.Sweep(wait); err != nil {
			t.Fatal(err)
		}
		select {
		case <-wait.Done():
			t.Fatal("interrupted upload remained after restart")
		case <-time.After(10 * time.Millisecond):
		}
	}
	if n := bot.count(); n != 2 {
		t.Fatalf("recovery left %d Telegram messages, expected two live documents", n)
	}
	path := fmt.Sprintf("/api/files/%d", file.ID)
	result := performAppRequest(t, app.Handler(), http.MethodGet, path+"/download", "", admin)
	if result.Code != http.StatusOK || !bytes.Equal(data, result.Body.Bytes()) {
		t.Fatalf("private Telegram download: status=%d size=%d", result.Code, result.Body.Len())
	}
	parts := app.entClient.PrivateFile.GetX(t.Context(), file.ID).StorageParts
	for i := range parts {
		parts[i].CreatedAt = time.Now().Add(-49 * time.Hour)
	}
	app.entClient.PrivateFile.UpdateOneID(file.ID).SetStorageParts(parts).SaveX(t.Context())
	bot.mu.Lock()
	bot.restrictDelete = true
	bot.mu.Unlock()
	readRemoteResponse(t, performAppRequest(t, app.Handler(), http.MethodDelete, path, "", admin), http.StatusOK, nil)
	readRemoteResponse(t, performAppRequest(t, app.Handler(), http.MethodGet, path+"/download", "", admin), http.StatusNotFound, nil)
	if app.entClient.PrivateFile.Query().Where(privatefile.IDEQ(file.ID)).ExistX(t.Context()) {
		t.Fatal("old Telegram object was not removed from Object Harbor")
	}
	if n := bot.count(); n != len(parts) {
		t.Fatalf("simulated Telegram retention: messages=%d parts=%d", n, len(parts))
	}
}

type testBotAPI struct {
	mu             sync.Mutex
	messages       map[int][]byte
	sent, failAt   int
	restrictDelete bool
	failDelete     bool
}

func (b *testBotAPI) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.messages)
}

func (b *testBotAPI) serveHTTP(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()
	answer := func(result any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	}
	reject := func(status int, description string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": status, "description": description})
	}
	switch {
	case r.URL.Path == "/bottest/getMe", r.URL.Path == "/bottest/getChat":
		answer(map[string]int{"id": 42})
	case r.URL.Path == "/bottest/sendDocument":
		b.sent++
		if b.sent == b.failAt {
			reject(500, "test write failure")
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			reject(400, err.Error())
			return
		}
		defer r.MultipartForm.RemoveAll()
		document, _, err := r.FormFile("document")
		if err != nil {
			reject(400, err.Error())
			return
		}
		defer document.Close()
		data, err := io.ReadAll(io.LimitReader(document, (16<<20)+1))
		if err != nil || len(data) > 16<<20 || bytes.Contains(data, []byte("plain textplain text")) {
			reject(400, "invalid ciphertext document")
			return
		}
		b.messages[b.sent] = data
		answer(map[string]any{"message_id": b.sent, "chat": map[string]int64{"id": -10042}, "document": map[string]any{"file_id": strconv.Itoa(b.sent), "file_size": len(data)}})
	case r.URL.Path == "/bottest/getFile":
		var request struct {
			FileID string `json:"file_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		id, _ := strconv.Atoi(request.FileID)
		if data, ok := b.messages[id]; ok {
			answer(map[string]any{"file_id": request.FileID, "file_path": request.FileID, "file_size": len(data)})
		} else {
			reject(404, "file not found")
		}
	case strings.HasPrefix(r.URL.Path, "/file/bottest/"):
		id, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/file/bottest/"))
		if data, ok := b.messages[id]; ok {
			_, _ = w.Write(data)
		} else {
			http.NotFound(w, r)
		}
	case r.URL.Path == "/bottest/deleteMessage":
		var request struct {
			MessageID int    `json:"message_id"`
			ChatID    string `json:"chat_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		if request.ChatID != "-10042" {
			reject(400, "unexpected chat ID")
			return
		}
		if b.failDelete {
			reject(500, "test deletion failure")
			return
		}
		if b.restrictDelete {
			reject(400, "Bad Request: message can't be deleted")
			return
		}
		if _, ok := b.messages[request.MessageID]; !ok {
			reject(400, "Bad Request: message to delete not found")
			return
		}
		delete(b.messages, request.MessageID)
		answer(true)
	default:
		http.NotFound(w, r)
	}
}
