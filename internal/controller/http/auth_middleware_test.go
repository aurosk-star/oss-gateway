package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
	"oneimg/internal/service"
)

func TestRequireAuthPlacesPrincipalInContext(t *testing.T) {
	fake := &authServiceFake{principal: domain.Principal{UserID: 1, Username: "admin", Role: domain.RoleAdmin}}
	router := gin.New()
	router.Use(RequireAuth(fake, false))
	router.GET("/protected", func(c *gin.Context) { c.JSON(http.StatusOK, c.MustGet(PrincipalContextKey)) })
	request := httptest.NewRequest(http.MethodGet, "/protected", nil)
	request.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "token"})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d", response.Code)
	}
}

var _ service.AuthService = (*authServiceFake)(nil)
var _ = context.Background
