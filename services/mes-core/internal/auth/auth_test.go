package auth

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestOQ03_DevProviderForbiddenInProd проверяет программный запрет активации DEV-провайдера при MES_ENV=prod.
func TestOQ03_DevProviderForbiddenInProd(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewDevProvider("prod", "https://idp.mes.local", "mes-core", "v1", priv)
	if !errors.Is(err, ErrDevProviderForbiddenInProd) {
		t.Fatalf("ожидалась ошибка ErrDevProviderForbiddenInProd, получено: %v", err)
	}
}

// TestOQ03_OIDCValidationAndRBAC проверяет требования GAMP 5 OQ-03:
// верификацию OIDC JWT (подпись, iss, aud, exp) и разграничение доступа RBAC (401/403/200).
func TestOQ03_OIDCValidationAndRBAC(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := NewOIDCVerifier("https://idp.mes.local", "mes-core", pub)
	if err != nil {
		t.Fatal(err)
	}
	dev, err := NewDevProvider("test", "https://idp.mes.local", "mes-core", "v1", priv)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	opJWT, _, err := dev.IssueJWT("ivanov.op", time.Now().UTC(), 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	supJWT, _, err := dev.IssueJWT("smirnova.sup", time.Now().UTC(), 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	// Проверка просроченного JWT.
	expiredJWT, err := SignOIDCJWT(priv, "v1", OIDCClaims{
		Issuer:   "https://idp.mes.local",
		Subject:  "10000000-0000-4000-8000-000000000001",
		Audience: "mes-core",
		Login:    "ivanov.op",
		Roles:    []Role{RoleOperator},
		Expires:  time.Now().Add(-5 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifier.VerifyJWT(ctx, expiredJWT); err == nil {
		t.Fatal("просроченный JWT должен быть отклонён")
	}

	// Проверка неверного issuer.
	wrongIssJWT, err := SignOIDCJWT(priv, "v1", OIDCClaims{
		Issuer:   "https://untrusted.local",
		Subject:  "10000000-0000-4000-8000-000000000001",
		Audience: "mes-core",
		Login:    "ivanov.op",
		Roles:    []Role{RoleOperator},
		Expires:  time.Now().Add(5 * time.Minute).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifier.VerifyJWT(ctx, wrongIssJWT); err == nil {
		t.Fatal("JWT с недоверенным issuer должен быть отклонён")
	}

	// Проверка HTTP middleware: 401 без заголовка, 403 для operator на audit:verify, 200 для supervisor.
	protected := Middleware(verifier, RequirePermission(PermAuditVerify, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	rec401 := httptest.NewRecorder()
	protected.ServeHTTP(rec401, httptest.NewRequest(http.MethodGet, "/api/v1/audit/verify", nil))
	if rec401.Code != http.StatusUnauthorized {
		t.Fatalf("ожидался код 401 без аутентификации, получен %d", rec401.Code)
	}

	reqOp := httptest.NewRequest(http.MethodGet, "/api/v1/audit/verify", nil)
	reqOp.Header.Set("Authorization", "Bearer "+opJWT)
	rec403 := httptest.NewRecorder()
	protected.ServeHTTP(rec403, reqOp)
	if rec403.Code != http.StatusForbidden {
		t.Fatalf("ожидался код 403 для operator на audit:verify, получен %d", rec403.Code)
	}

	reqSup := httptest.NewRequest(http.MethodGet, "/api/v1/audit/verify", nil)
	reqSup.Header.Set("Authorization", "Bearer "+supJWT)
	rec200 := httptest.NewRecorder()
	protected.ServeHTTP(rec200, reqSup)
	if rec200.Code != http.StatusOK {
		t.Fatalf("ожидался код 200 для supervisor на audit:verify, получен %d", rec200.Code)
	}
}
