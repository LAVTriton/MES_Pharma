package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/config"
)

func TestHealthzAndSecurityHeaders(t *testing.T) {
	h := NewRouter(config.Config{Env: "test"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ожидался код 200, получен %d", rec.Code)
	}
	for _, k := range []string{"Content-Security-Policy", "X-Frame-Options", "Strict-Transport-Security", "X-Content-Type-Options"} {
		if rec.Header().Get(k) == "" {
			t.Errorf("отсутствует заголовок безопасности %s", k)
		}
	}
}
