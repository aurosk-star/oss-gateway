package http

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
)

type envelope struct {
	Code    int    `json:"code"`
	Msg     string `json:"msg"`
	Message string `json:"message"`
	Data    any    `json:"data"`
}

func respond(c *gin.Context, status int, message string, data any) {
	c.JSON(status, envelope{Code: status, Msg: message, Message: message, Data: data})
}

func respondError(c *gin.Context, err error) {
	switch {
	case domain.IsKind(err, domain.KindValidation):
		respond(c, http.StatusBadRequest, err.Error(), nil)
	case domain.IsKind(err, domain.KindUnauthorized):
		respond(c, http.StatusUnauthorized, err.Error(), nil)
	case domain.IsKind(err, domain.KindForbidden):
		respond(c, http.StatusForbidden, err.Error(), nil)
	case domain.IsKind(err, domain.KindNotFound):
		respond(c, http.StatusNotFound, err.Error(), nil)
	case domain.IsKind(err, domain.KindConflict):
		respond(c, http.StatusConflict, err.Error(), nil)
	case domain.IsKind(err, domain.KindUnavailable):
		respond(c, http.StatusServiceUnavailable, err.Error(), nil)
	default:
		respond(c, http.StatusInternalServerError, "internal server error", nil)
	}
}
