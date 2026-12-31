package httpserver

import (
	"net/http/httptest"
	"strings"
	"testing"

	"logview/internal/config"
)

func TestHandleTailOnlyResolvesConfiguredFile(t *testing.T) {
	cfg := config.Defaults()
	server := New(cfg, nil, nil)
	response := httptest.NewRecorder()
	request := httptest.NewRequest("GET", "/api/logs/tail?source=file:unknown", nil)
	server.Handler().ServeHTTP(response, request)
	if response.Code != 404 {
		t.Fatalf("got status %d", response.Code)
	}
}

func TestHandleConfigReportsFeatureFlags(t *testing.T) {
	cfg := config.Defaults()
	cfg.GPU = false
	server := New(cfg, nil, nil)
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest("GET", "/api/config", nil))
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"gpu":false`) {
		t.Fatalf("unexpected response: %d %s", response.Code, response.Body.String())
	}
}
