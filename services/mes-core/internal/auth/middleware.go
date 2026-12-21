package auth

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
)

type ctxKeyPrincipal struct{}

// WithPrincipal помещает Principal в контекст запроса.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, ctxKeyPrincipal{}, p)
}

// PrincipalFromContext извлекает Principal из контекста запроса.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(ctxKeyPrincipal{}).(Principal)
	return p, ok
}

// Middleware проверяет заголовок Authorization: Bearer <JWT> и помещает Principal в контекст.
func Middleware(verifier TokenVerifier, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawHeader := strings.TrimSpace(r.Header.Get("Authorization"))
		if !strings.HasPrefix(rawHeader, "Bearer ") {
			writeAuthError(w, http.StatusUnauthorized, "UNAUTHORIZED", "отсутствует заголовок Authorization Bearer")
			return
		}
		bearer := strings.TrimSpace(strings.TrimPrefix(rawHeader, "Bearer "))
		principal, err := verifier.VerifyJWT(r.Context(), bearer)
		if err != nil {
			writeAuthError(w, http.StatusUnauthorized, "UNAUTHORIZED", "сессия недействительна или истекла")
			return
		}
		principal.ClientIP = extractClientIP(r)
		principal.TerminalID = strings.TrimSpace(r.Header.Get("X-Terminal-ID"))
		if principal.TerminalID == "" {
			principal.TerminalID = "web-client"
		}
		next.ServeHTTP(w, r.WithContext(WithPrincipal(r.Context(), principal)))
	})
}

// RequirePermission ограничивает доступ к обработчику наличием указанного разрешения RBAC.
func RequirePermission(perm Permission, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, ok := PrincipalFromContext(r.Context())
		if !ok {
			writeAuthError(w, http.StatusUnauthorized, "UNAUTHORIZED", "требуется аутентификация")
			return
		}
		if !HasPermission(principal.Roles, perm) {
			writeAuthError(w, http.StatusForbidden, "FORBIDDEN", "отсутствует требуемое разрешение: "+string(perm))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func extractClientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	if r.RemoteAddr != "" {
		return r.RemoteAddr
	}
	return "127.0.0.1"
}

func writeAuthError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"code":    code,
		"message": message,
	})
}
