package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"

	"project/internal/model"
	"project/internal/service"
	"project/pkg/endpoint"
)

// RegisterDictionaryAuthorizationRoutes must be mounted before operation/body
// logging. This is a purpose-limited assertion from the existing permission
// owner; it is not a dictionary data API and never accepts a user bearer token
// as a substitute for the dedicated deployment credential.
func RegisterDictionaryAuthorizationRoutes(router *endpoint.Catalog) {
	router.POST("/internal/platformconfig/authorize", handleDictionaryAuthorization)
}

func handleDictionaryAuthorization(c *endpoint.Call) {
	c.Header("Cache-Control", "no-store")
	configured := os.Getenv("TP_PLATFORMCONFIG_AUTHORIZATION_TOKEN")
	presented := c.GetHeader("X-TP-Service-Token")
	if os.Getenv("TP_PLATFORMCONFIG_OWNER") != "encore" || len(configured) < 32 {
		c.JSON(http.StatusServiceUnavailable, map[string]any{"errorCode": "DICTIONARY_AUTHORIZATION_UNAVAILABLE"})
		return
	}
	if len(configured) != len(presented) || subtle.ConstantTimeCompare([]byte(configured), []byte(presented)) != 1 {
		c.JSON(http.StatusForbidden, map[string]any{"errorCode": "DICTIONARY_AUTHORIZATION_DENIED"})
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8*1024)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	var request model.DictionaryAuthorizationRequest
	if err := decoder.Decode(&request); err != nil {
		c.JSON(http.StatusBadRequest, map[string]any{"errorCode": "INVALID_DICTIONARY_AUTHORIZATION"})
		return
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		c.JSON(http.StatusBadRequest, map[string]any{"errorCode": "INVALID_DICTIONARY_AUTHORIZATION"})
		return
	}
	result, err := service.AuthorizeCurrentDictionaryOperation(c.Request.Context(), request)
	if errors.Is(err, service.ErrDictionaryPermissionDenied) {
		c.JSON(http.StatusForbidden, map[string]any{"errorCode": "DICTIONARY_AUTHORIZATION_DENIED"})
		return
	}
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, map[string]any{"errorCode": "DICTIONARY_AUTHORIZATION_UNAVAILABLE"})
		return
	}
	c.JSON(http.StatusOK, result)
}
