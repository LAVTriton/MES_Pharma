package crypto

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestEd25519ProviderSignVerify(t *testing.T) {
	p, err := NewEphemeralEd25519Provider("v1")
	if err != nil {
		t.Fatalf("ошибка создания провайдера: %v", err)
	}
	payload := []byte("mes-pharma-audit-payload")
	hash := p.HashSHA256(payload)
	if len(hash) != 64 {
		t.Fatalf("ожидалась длина SHA-256 64 символа, получено %d", len(hash))
	}

	ctx := context.Background()
	sig, err := p.Sign(ctx, payload)
	if err != nil {
		t.Fatalf("ошибка подписи: %v", err)
	}
	if err := p.Verify(ctx, payload, sig); err != nil {
		t.Fatalf("подпись должна пройти проверку: %v", err)
	}
	if err := p.Verify(ctx, []byte("tampered"), sig); err == nil {
		t.Fatal("ожидалась ошибка проверки при подмене данных")
	}
}

func TestVaultTransitProviderTLS13(t *testing.T) {
	local, err := NewEphemeralEd25519Provider("v1")
	if err != nil {
		t.Fatal(err)
	}

	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		t.Fatal(err)
	}
	ephemeralAuth := hex.EncodeToString(buf)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.TLS.Version != tls.VersionTLS13 {
			http.Error(w, "требуется TLS 1.3", http.StatusUpgradeRequired)
			return
		}
		if r.Header.Get("X-Vault-Token") != ephemeralAuth {
			http.Error(w, "unauthorized", http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/v1/transit/sign/mes-audit":
			var req vaultSignReq
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			raw, err := base64.StdEncoding.DecodeString(req.Input)
			if err != nil {
				http.Error(w, "bad base64", http.StatusBadRequest)
				return
			}
			sig, err := local.Sign(r.Context(), raw)
			if err != nil {
				http.Error(w, "sign error", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"signature":   "vault:v1:" + base64.StdEncoding.EncodeToString(sig),
					"key_version": 1,
				},
			})
		case "/v1/transit/verify/mes-audit":
			var req vaultVerifyReq
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
			raw, _ := base64.StdEncoding.DecodeString(req.Input)
			const prefix = "vault:v1:"
			valid := false
			if len(req.Signature) > len(prefix) && req.Signature[:len(prefix)] == prefix {
				sigBytes, err := base64.StdEncoding.DecodeString(req.Signature[len(prefix):])
				if err == nil && local.Verify(r.Context(), raw, sigBytes) == nil {
					valid = true
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"valid": valid},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	srv.StartTLS()
	defer srv.Close()

	provider, err := NewVaultTransitProvider(VaultConfig{
		BaseURL:    srv.URL,
		KeyName:    "mes-audit",
		KeyVersion: "v1",
		AuthValue:  ephemeralAuth,
		TLSConfig:  srv.Client().Transport.(*http.Transport).TLSClientConfig,
	})
	if err != nil {
		t.Fatalf("ошибка создания VaultTransitProvider: %v", err)
	}

	ctx := context.Background()
	data := []byte("vault-protected-record")
	sig, err := provider.Sign(ctx, data)
	if err != nil {
		t.Fatalf("ошибка Vault Sign: %v", err)
	}
	if err := provider.Verify(ctx, data, sig); err != nil {
		t.Fatalf("ошибка Vault Verify: %v", err)
	}
	if err := provider.Verify(ctx, []byte("corrupted"), sig); err == nil {
		t.Fatal("ожидалась ошибка проверки для изменённых данных")
	}
}
