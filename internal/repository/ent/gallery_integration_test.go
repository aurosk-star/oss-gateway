//go:build integration

package ent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"oneimg/ent/folder"
	"oneimg/ent/image"
	"oneimg/ent/tag"
	"oneimg/ent/user"
	controller "oneimg/internal/controller/http"
	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
	"oneimg/internal/platform/postgres"
	"oneimg/internal/service"
)

func TestGalleryQueriesAndMutations(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := postgres.NewEntClient(db)
	t.Cleanup(func() { _ = client.Close() })
	if err := postgres.EnsureSchema(ctx, client); err != nil {
		t.Fatal(err)
	}
	settings := NewAuthSettingsRepository(client)
	if _, err := settings.Get(ctx); err != nil {
		t.Fatal(err)
	}
	name := "gallery-" + uuid.NewString()
	tagName := uuid.NewString()[:8]
	// Reserve superadmin ID on clean databases so cross-user assertions are
	// independent of whether this test runs by itself or after bootstrap.
	client.User.Create().SetUsername(name + "-reserved").SetPasswordHash("unused").SetRole(domain.RoleAdmin).SaveX(ctx)
	member := client.User.Create().SetUsername(name + "-member").SetPasswordHash("unused").SaveX(ctx)
	admin := client.User.Create().SetUsername(name + "-admin").SetPasswordHash("unused").SetRole(domain.RoleAdmin).SaveX(ctx)
	bucket := client.StorageBucket.Create().SetName(name).SetType("default").SaveX(ctx)
	t.Cleanup(func() {
		_, _ = client.Folder.Delete().Where(folder.UserIDEQ(member.ID)).Exec(ctx)
		_, _ = client.Image.Delete().Where(image.BucketIDEQ(bucket.ID)).Exec(ctx)
		_, _ = client.Tag.Delete().Where(tag.NameEQ(tagName)).Exec(ctx)
		_ = client.StorageBucket.DeleteOneID(bucket.ID).Exec(ctx)
		_, _ = client.User.Delete().Where(user.UsernameHasPrefix(name)).Exec(ctx)
	})
	makeImage := func(ownerID, folderID int, ownerUUID, filename string) int {
		key := name + "-" + filename
		row := client.Image.Create().SetObjectKey(key).SetThumbnailKey(key + "-thumb").
			SetFilename(filename + ".png").SetMimeType("image/png").SetThumbnailMime("image/png").
			SetWidth(1).SetHeight(1).SetFileSize(10).SetThumbnailSize(5).
			SetUserID(ownerID).SetBucketID(bucket.ID).SetFolderID(folderID).SetUUID(ownerUUID).
			SetURL("/uploads/" + key + ".png").SetThumbnail("/uploads/" + key + "-thumb.png").SaveX(ctx)
		client.ImageReplica.Create().SetImageID(row.ID).SetBucketID(bucket.ID).
			SetFileSize(10).SetThumbnailSize(5).SetURL(row.URL).SetThumbnail(row.Thumbnail).SaveX(ctx)
		return row.ID
	}
	memberActor := domain.Principal{UserID: member.ID, Role: domain.RoleUser, PermissionCodes: []string{"tag:create"}}
	adminActor := domain.Principal{UserID: admin.ID, Role: domain.RoleAdmin}
	tokenActor := adminActor
	tokenActor.APIToken = true
	guestActor := domain.Principal{UserID: -1234, Role: domain.RoleGuest, Username: uuid.NewString()}
	blockedImage := 0
	api := service.NewGalleryService(NewGalleryRepository(client), settings, func(ctx context.Context, actor domain.Principal, id int) error {
		if actor.UserID != member.ID || id == blockedImage {
			return domain.Wrap(domain.KindInternal, "temporary storage failure", nil)
		}
		return client.Image.DeleteOneID(id).Exec(ctx)
	})
	router := gin.New()
	controller.NewGalleryController(api).Register(router.Group("/api"), func(scope string) gin.HandlerFunc {
		return func(c *gin.Context) {
			actor, ok := map[string]domain.Principal{
				"member": memberActor, "admin": adminActor, "token": tokenActor, "guest": guestActor,
			}[c.GetHeader("X-Test-Actor")]
			switch {
			case !ok:
				c.AbortWithStatus(http.StatusUnauthorized)
			case actor.APIToken && scope != "image:read":
				c.AbortWithStatus(http.StatusForbidden)
			default:
				c.Set(controller.PrincipalContextKey, actor)
			}
		}
	})
	request := func(method, path, actor, body string, want int) map[string]any {
		t.Helper()
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-Actor", actor)
		router.ServeHTTP(recorder, req)
		if recorder.Code != want {
			t.Fatalf("%s %s returned %d, want %d, body %s", method, path, recorder.Code, want, recorder.Body.String())
		}
		envelope := make(map[string]any)
		if recorder.Body.Len() != 0 {
			if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
		}
		return envelope
	}
	createFolder := func(folderName string) int {
		envelope := request(http.MethodPost, "/folders", "member", `{"name":"`+folderName+`","description":"example"}`, 200)
		return int(envelope["data"].(map[string]any)["id"].(float64))
	}
	folderID := createFolder("Straße")
	folderPath := "/folders/" + strconv.Itoa(folderID)
	request(http.MethodPost, "/folders", "member", `{"name":"STRASSE"}`, 409)
	request(http.MethodPut, folderPath, "admin", `{"name":"unavailable"}`, 404)
	request(http.MethodGet, "/folders", "guest", "", 403)
	request(http.MethodGet, "/folders", "token", "", 403)

	one := makeImage(member.ID, folderID, member.Username, "first")
	two := makeImage(admin.ID, 0, admin.Username, "second")
	guestFirst := makeImage(guestActor.UserID, 0, guestActor.Username, "guest-first")
	makeImage(guestActor.UserID, 0, uuid.NewString(), "guest-mismatch")
	onePath := "/images/" + strconv.Itoa(one)
	request(http.MethodGet, onePath, "member", "", 200)
	request(http.MethodGet, onePath, "admin", "", 403)
	request(http.MethodGet, onePath, "token", "", 403)
	request(http.MethodGet, "/images?scope=all", "token", "", 403)
	request(http.MethodGet, "/images/"+strconv.Itoa(two), "token", "", 200)
	request(http.MethodGet, "/images/"+strconv.Itoa(guestFirst), "guest", "", 200)
	request(http.MethodGet, "/images", "", "", 401)
	guestList := request(http.MethodGet, "/images", "guest", "", 200)
	if guestList["data"].(map[string]any)["total"] != float64(1) {
		t.Fatalf("guest gallery leaked another identity: %#v", guestList)
	}
	managed := request(http.MethodGet, "/admin/images?role=guest&sort_by=filename&sort_order=asc&search=guest-", "admin", "", 200)
	if len(managed["data"].(map[string]any)["images"].([]any)) < 2 {
		t.Fatalf("role filter failed: %#v", managed)
	}
	request(http.MethodGet, "/images?folder_id="+strconv.Itoa(folderID), "admin", "", 404)
	request(http.MethodGet, "/images?folder_id=%2B1", "member", "", 400)
	request(http.MethodGet, "/images?folder_id="+strconv.Itoa(folderID)+"&folder_id=0", "member", "", 400)
	folderList := request(http.MethodGet, "/folders", "member", "", 200)["data"].(map[string]any)
	if folderList["folders"].([]any)[0].(map[string]any)["image_count"] != float64(1) {
		t.Fatalf("folder image count = %#v", folderList)
	}

	tagBody := `{"name":"` + tagName + `"}`
	tagEnvelope := request(http.MethodPost, "/tags", "member", tagBody, 200)
	tagID := strconv.Itoa(int(tagEnvelope["data"].(map[string]any)["id"].(float64)))
	request(http.MethodGet, "/tags", "token", "", 200)
	request(http.MethodPost, "/tags", "token", tagBody, 403)
	request(http.MethodPut, "/tags/"+tagID, "member", tagBody, 403)
	for _, operation := range []struct {
		method, path, body string
		status             int
	}{
		{http.MethodPost, "/images/tag", `{"id":` + strconv.Itoa(one) + `,"tag":"` + tagID + `"}`, 200},
		{http.MethodPost, "/images/tag", `{"id":` + strconv.Itoa(one) + `,"tag":"` + tagID + `"}`, 400},
		{http.MethodPost, "/images/tags", `{"image_ids":[` + strconv.Itoa(one) + `],"tag_id":"` + tagID + `"}`, 200},
		{http.MethodDelete, "/images/tags", `{"image_ids":[` + strconv.Itoa(one) + `,` + strconv.Itoa(two) + `],"tag_id":"` + tagID + `"}`, 403},
	} {
		request(operation.method, operation.path, "member", operation.body, operation.status)
	}
	tagged := request(http.MethodGet, "/images?tags="+tagID+"&bucket="+strconv.Itoa(bucket.ID), "member", "", 200)["data"].(map[string]any)
	if tagged["total"] != float64(1) {
		t.Fatalf("tag + bucket filters = %#v", tagged)
	}
	request(http.MethodDelete, "/images/tag", "member", `{"id":`+strconv.Itoa(one)+`,"tag":`+tagID+`}`, 200)
	tagged = request(http.MethodGet, "/images?tags=0", "member", "", 200)["data"].(map[string]any)
	if tagged["total"] != float64(1) {
		t.Fatalf("untagged filter = %#v", tagged)
	}

	request(http.MethodPut, "/images/folder", "member", `{"folder_id":0,"image_ids":[`+strconv.Itoa(one)+`,`+strconv.Itoa(two)+`]}`, 404)
	if actual := client.Image.GetX(ctx, one).FolderID; actual != folderID {
		t.Fatalf("failed mixed-ownership move changed image folder to %d", actual)
	}
	request(http.MethodDelete, folderPath, "member", "", 200)
	if actual := client.Image.GetX(ctx, one).FolderID; actual != 0 {
		t.Fatalf("metadata-only deletion left image folder = %d", actual)
	}
	folderID = createFolder("Straße")
	folderPath = "/folders/" + strconv.Itoa(folderID)
	request(http.MethodPut, "/images/folder", "member", `{"folder_id":`+strconv.Itoa(folderID)+`,"image_ids":[`+strconv.Itoa(one)+`]}`, 200)
	blockedImage = one
	request(http.MethodDelete, folderPath, "member", `{"delete_images":true,"confirm_name":"wrong"}`, 400)
	deleteBody := `{"delete_images":true,"confirm_name":"Straße"}`
	incomplete := request(http.MethodDelete, folderPath, "member", deleteBody, 502)
	if incomplete["error_code"] != "folder_delete_failed" || incomplete["data"].(map[string]any)["remaining_count"] != float64(1) {
		t.Fatalf("retry response = %#v", incomplete)
	}
	request(http.MethodPut, "/images/folder", "member", `{"folder_id":0,"image_ids":[`+strconv.Itoa(one)+`]}`, 409)
	blockedImage = 0
	request(http.MethodDelete, folderPath, "member", deleteBody, 200)
	request(http.MethodDelete, folderPath, "member", deleteBody, 200)
	request(http.MethodGet, onePath, "member", "", 404)
}
