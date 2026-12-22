// Пакет httpapi содержит HTTP-маршрутизацию, аутентификацию, RBAC и обработчики API ядра MES_Pharma.
package httpapi

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/config"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/crypto"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/ebr"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/equipment"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/esign"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/integrations"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/inventory"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/recipes"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/reports"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/storage/postgres"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/weighdispense"
)

const maxJSONBodyBytes = 1 << 20 // 1 MiB

// Dependencies объединяет инициализированные сервисы ядра безопасности и производственных модулей.
type Dependencies struct {
	Crypto        crypto.Provider
	Audit         *audit.Service
	Verifier      auth.TokenVerifier
	DevProvider   *auth.DevProvider
	ESign         *esign.Service
	Equipment     *equipment.Service
	Recipes       *recipes.Service
	Inventory     *inventory.Service
	WeighDispense *weighdispense.Service
	EBR           *ebr.Service
	SimDevices    *weighdispense.SimulatedDeviceClient
	Integrations  *integrations.Service
	Reports       *reports.Service
	PGStore       *postgres.Store
}

// Close освобождает ресурсы внешних подключений (включая пул PostgreSQL).
func (d Dependencies) Close() {
	if d.PGStore != nil {
		d.PGStore.Close()
	}
}

// BuildDependencies инициализирует криптопровайдер, журнал аудита, OIDC/RBAC, электронные подписи
// и производственные модули Этапа 2 (оборудование, рецептуры MBR, движение сырья).
func BuildDependencies(cfg config.Config) (Dependencies, error) {
	var (
		provider crypto.Provider
		jwtPub   ed25519.PublicKey
		jwtPriv  ed25519.PrivateKey
		err      error
	)

	switch strings.ToLower(strings.TrimSpace(cfg.CryptoProvider)) {
	case "", "ed25519":
		var edProv *crypto.Ed25519Provider
		if cfg.CryptoKeyB64 != "" {
			edProv, err = crypto.NewEd25519ProviderFromBase64(cfg.CryptoKeyB64, cfg.CryptoKeyVersion)
		} else {
			if cfg.Env == "prod" {
				return Dependencies{}, errors.New("в среде PROD запрещена генерация эфемерного ключа: настройте Vault Transit или MES_CRYPTO_ED25519_KEY_B64")
			}
			edProv, err = crypto.NewEphemeralEd25519Provider(cfg.CryptoKeyVersion)
		}
		if err != nil {
			return Dependencies{}, err
		}
		provider = edProv
		jwtPub = edProv.PublicKey()
		jwtPriv = edProv.PrivateKey()
	case "vault":
		vaultProv, vErr := crypto.NewVaultTransitProvider(crypto.VaultConfig{
			BaseURL:    cfg.VaultAddr,
			KeyName:    cfg.VaultKeyName,
			KeyVersion: cfg.CryptoKeyVersion,
			AuthValue:  cfg.VaultAuthValue,
		})
		if vErr != nil {
			return Dependencies{}, vErr
		}
		provider = vaultProv
		if cfg.CryptoKeyB64 != "" {
			edProv, eErr := crypto.NewEd25519ProviderFromBase64(cfg.CryptoKeyB64, cfg.CryptoKeyVersion)
			if eErr != nil {
				return Dependencies{}, eErr
			}
			jwtPub = edProv.PublicKey()
			jwtPriv = edProv.PrivateKey()
		} else if cfg.Env != "prod" {
			edProv, eErr := crypto.NewEphemeralEd25519Provider(cfg.CryptoKeyVersion)
			if eErr != nil {
				return Dependencies{}, eErr
			}
			jwtPub = edProv.PublicKey()
			jwtPriv = edProv.PrivateKey()
		} else {
			return Dependencies{}, errors.New("в среде PROD требуется настройка открытого ключа OIDC IdP")
		}
	default:
		return Dependencies{}, fmt.Errorf("неизвестный криптопровайдер: %q", cfg.CryptoProvider)
	}

	var (
		pgStore   *postgres.Store
		auditRepo audit.Repository = audit.NewMemoryRepository()
		anchor    audit.AnchorSink = audit.NoopAnchorSink{}
	)
	if strings.TrimSpace(cfg.DatabaseURL) != "" {
		pgStore, err = postgres.Connect(context.Background(), cfg.DatabaseURL)
		if err != nil {
			return Dependencies{}, fmt.Errorf("подключение к PostgreSQL: %w", err)
		}
		auditRepo = pgStore.AuditRepository()
		anchor = pgStore.AnchorSink()
	}
	if strings.TrimSpace(cfg.SyslogAddr) != "" {
		anchor = audit.SyslogAnchorSink{
			Address:  cfg.SyslogAddr,
			Hostname: "mes-core",
			AppName:  "mes-audit",
			UseTLS:   cfg.Env != "dev",
		}
	}

	auditSvc, err := audit.NewService(auditRepo, provider, anchor)
	if err != nil {
		return Dependencies{}, err
	}

	verifier, err := auth.NewOIDCVerifier(cfg.OIDCIssuer, cfg.OIDCAudience, jwtPub)
	if err != nil {
		return Dependencies{}, err
	}

	var (
		devProv   *auth.DevProvider
		directory auth.DirectoryAuthenticator
	)
	if cfg.Env != "prod" {
		devProv, err = auth.NewDevProvider(cfg.Env, cfg.OIDCIssuer, cfg.OIDCAudience, provider.KeyVersion(), jwtPriv)
		if err != nil {
			return Dependencies{}, err
		}
		directory = devProv
	}

	esignSvc, err := esign.NewService(provider, auditSvc, directory, cfg.ReAuthMaxAge)
	if err != nil {
		return Dependencies{}, err
	}

	eqSvc, err := equipment.NewService(auditSvc, esignSvc)
	if err != nil {
		return Dependencies{}, err
	}
	recSvc, err := recipes.NewService(auditSvc, esignSvc)
	if err != nil {
		return Dependencies{}, err
	}
	invSvc, err := inventory.NewService(auditSvc, esignSvc)
	if err != nil {
		return Dependencies{}, err
	}

	var (
		scaleClient   weighdispense.ScaleClient
		printerClient weighdispense.LabelPrinterClient
		simDevices    *weighdispense.SimulatedDeviceClient
	)
	if strings.TrimSpace(cfg.DeviceGatewayURL) != "" {
		gwClient, gwErr := weighdispense.NewHTTPGatewayClient(cfg.DeviceGatewayURL, 5*time.Second)
		if gwErr != nil {
			return Dependencies{}, gwErr
		}
		scaleClient = gwClient
		printerClient = gwClient
	} else if cfg.Env != "prod" {
		simDevices = weighdispense.NewSimulatedDeviceClient()
		scaleClient = simDevices
		printerClient = simDevices
	} else {
		fc := weighdispense.FailClosedDeviceClient{}
		scaleClient = fc
		printerClient = fc
	}

	wdSvc, err := weighdispense.NewService(auditSvc, esignSvc, eqSvc, recSvc, invSvc, scaleClient, printerClient)
	if err != nil {
		return Dependencies{}, err
	}
	ebrSvc, err := ebr.NewService(auditSvc, esignSvc, eqSvc, recSvc, wdSvc)
	if err != nil {
		return Dependencies{}, err
	}
	intSvc, err := integrations.NewService(integrations.Config{
		Env:    cfg.Env,
		Mode:   integrations.Mode(cfg.IntegrationMode),
		HubURL: cfg.IntegrationHubURL,
	}, auditSvc)
	if err != nil {
		return Dependencies{}, err
	}
	repSvc, err := reports.NewService(provider, auditSvc, esignSvc, eqSvc, recSvc, invSvc, wdSvc, ebrSvc)
	if err != nil {
		return Dependencies{}, err
	}

	if pgStore != nil {
		hydrateCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if sigs, hErr := pgStore.LoadSignatures(hydrateCtx); hErr != nil {
			pgStore.Close()
			return Dependencies{}, fmt.Errorf("гидратация электронных подписей: %w", hErr)
		} else {
			esignSvc.Hydrate(sigs)
		}
		if rooms, eqs, lcs, logs, hErr := pgStore.LoadEquipmentState(hydrateCtx); hErr != nil {
			pgStore.Close()
			return Dependencies{}, fmt.Errorf("гидратация оборудования: %w", hErr)
		} else {
			eqSvc.Hydrate(rooms, eqs, lcs, logs)
		}
		if recs, hErr := pgStore.LoadRecipes(hydrateCtx); hErr != nil {
			pgStore.Close()
			return Dependencies{}, fmt.Errorf("гидратация рецептур MBR: %w", hErr)
		} else {
			recSvc.Hydrate(recs)
		}
		if lots, hus, mvs, hErr := pgStore.LoadInventoryState(hydrateCtx); hErr != nil {
			pgStore.Close()
			return Dependencies{}, fmt.Errorf("гидратация склада: %w", hErr)
		} else {
			invSvc.Hydrate(lots, hus, mvs)
		}
		if disps, hErr := pgStore.LoadDispenseRecords(hydrateCtx); hErr != nil {
			pgStore.Close()
			return Dependencies{}, fmt.Errorf("гидратация взвешиваний: %w", hErr)
		} else {
			wdSvc.Hydrate(disps)
		}
		if batches, steps, devs, rels, hErr := pgStore.LoadEBRState(hydrateCtx, recSvc); hErr != nil {
			pgStore.Close()
			return Dependencies{}, fmt.Errorf("гидратация eBR: %w", hErr)
		} else {
			ebrSvc.Hydrate(batches, steps, devs, rels)
		}
		if evs, hErr := pgStore.LoadIntegrationEvents(hydrateCtx); hErr != nil {
			pgStore.Close()
			return Dependencies{}, fmt.Errorf("гидратация журнала интеграций: %w", hErr)
		} else {
			intSvc.Hydrate(evs)
		}
		if dossiers, hErr := pgStore.LoadBatchDossiers(hydrateCtx); hErr != nil {
			pgStore.Close()
			return Dependencies{}, fmt.Errorf("гидратация архива отчётов GMP: %w", hErr)
		} else {
			repSvc.Hydrate(dossiers)
		}
		esignSvc.SetStore(pgStore)
		eqSvc.SetStore(pgStore)
		recSvc.SetStore(pgStore)
		invSvc.SetStore(pgStore)
		wdSvc.SetStore(pgStore)
		ebrSvc.SetStore(pgStore)
		intSvc.SetStore(pgStore)
		repSvc.SetStore(pgStore)
	}

	deps := Dependencies{
		Crypto:        provider,
		Audit:         auditSvc,
		Verifier:      verifier,
		DevProvider:   devProv,
		ESign:         esignSvc,
		Equipment:     eqSvc,
		Recipes:       recSvc,
		Inventory:     invSvc,
		WeighDispense: wdSvc,
		EBR:           ebrSvc,
		SimDevices:    simDevices,
		Integrations:  intSvc,
		Reports:       repSvc,
		PGStore:       pgStore,
	}

	// Преднастроенные демонстрационные данные загружаются строго в среде DEV (в PROD — программный запрет).
	if cfg.Env == "dev" {
		if err := seedDevData(deps); err != nil {
			return Dependencies{}, fmt.Errorf("ошибка инициализации демонстрационных данных DEV: %w", err)
		}
	}

	return deps, nil
}

// BuildRouter собирает зависимости и возвращает готовый HTTP-маршрутизатор.
func BuildRouter(cfg config.Config, logger *slog.Logger) (http.Handler, error) {
	deps, err := BuildDependencies(cfg)
	if err != nil {
		return nil, err
	}
	return NewRouter(cfg, logger, deps), nil
}

// NewRouter формирует маршруты служебных и прикладных API Этапов 1 и 2.
func NewRouter(cfg config.Config, logger *slog.Logger, deps Dependencies) http.Handler {
	mux := http.NewServeMux()

	healthHandler := func(w http.ResponseWriter, r *http.Request) {
		dbState := "in-memory"
		if deps.PGStore != nil {
			if err := deps.PGStore.Ping(r.Context()); err != nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "degraded", "db": "unreachable"})
				return
			}
			dbState = "connected"
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "db": dbState})
	}
	readyHandler := func(w http.ResponseWriter, r *http.Request) {
		dbState := "in-memory"
		if deps.PGStore != nil {
			if err := deps.PGStore.Ping(r.Context()); err != nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not_ready", "db": "unreachable"})
				return
			}
			dbState = "connected"
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"status":          "ready",
			"env":             cfg.Env,
			"db":              dbState,
			"crypto_provider": deps.Crypto.ProviderID(),
			"key_version":     deps.Crypto.KeyVersion(),
		})
	}

	mux.HandleFunc("GET /healthz", healthHandler)
	mux.HandleFunc("GET /api/healthz", healthHandler)
	mux.HandleFunc("GET /readyz", readyHandler)
	mux.HandleFunc("GET /api/readyz", readyHandler)

	// DEV-эндпоинты выпуска JWT регистрируются исключительно вне среды PROD.
	if cfg.Env != "prod" && deps.DevProvider != nil {
		mux.HandleFunc("GET /api/v1/auth/dev-accounts", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]any{
				"env":      cfg.Env,
				"accounts": deps.DevProvider.ListAccounts(),
			})
		})
		mux.HandleFunc("POST /api/v1/auth/dev-token", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Login     string `json:"login"`
				FreshAuth *bool  `json:"fresh_auth,omitempty"`
			}
			if err := decodeJSONBody(w, r, &req); err != nil {
				writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
				return
			}
			authTime := time.Now().UTC()
			if req.FreshAuth != nil && !*req.FreshAuth {
				authTime = authTime.Add(-10 * time.Minute)
			}
			jwtStr, principal, err := deps.DevProvider.IssueJWT(req.Login, authTime, 30*time.Minute)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"access_jwt": jwtStr,
				"token_type": "Bearer",
				"expires_in": 1800,
				"principal":  principal,
			})
		})
	}

	withAuth := func(h http.Handler) http.Handler {
		return auth.Middleware(deps.Verifier, h)
	}
	withPerm := func(perm auth.Permission, h http.HandlerFunc) http.Handler {
		return withAuth(auth.RequirePermission(perm, h))
	}

	// Информация о текущем аутентифицированном пользователе и его правах.
	mux.Handle("GET /api/v1/auth/me", withAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := auth.PrincipalFromContext(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "требуется аутентификация")
			return
		}
		writeJSON(w, http.StatusOK, p)
	})))

	// Журнал аудита (только чтение и верификация целостности).
	mux.Handle("GET /api/v1/audit", withPerm(auth.PermAuditRead, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		filter := audit.Filter{
			EntityType: strings.TrimSpace(q.Get("entity_type")),
			ActorID:    strings.TrimSpace(q.Get("actor_id")),
			Action:     strings.TrimSpace(q.Get("action")),
			Limit:      parseIntQuery(q.Get("limit"), 50),
			Offset:     parseIntQuery(q.Get("offset"), 0),
		}
		items, total, err := deps.Audit.List(r.Context(), filter)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "AUDIT_READ_ERROR", "ошибка чтения журнала аудита")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items":  items,
			"total":  total,
			"limit":  filter.Limit,
			"offset": filter.Offset,
		})
	}))

	mux.Handle("GET /api/v1/audit/verify", withPerm(auth.PermAuditVerify, func(w http.ResponseWriter, r *http.Request) {
		report, err := deps.Audit.VerifyChain(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "AUDIT_VERIFY_ERROR", "ошибка проверки целостности журнала аудита")
			return
		}
		writeJSON(w, http.StatusOK, report)
	}))

	// Электронные подписи по 21 CFR Part 11 и правило «четыре глаза».
	mux.Handle("POST /api/v1/esign/sign", withPerm(auth.PermESignSign, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req esign.SignRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		rec, err := deps.ESign.Sign(r.Context(), p, req)
		if err != nil {
			handleESignError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, rec)
	}))

	mux.Handle("POST /api/v1/esign/cosign", withPerm(auth.PermESignCosign, func(w http.ResponseWriter, r *http.Request) {
		p, _ := auth.PrincipalFromContext(r.Context())
		var req esign.CosignRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "BAD_REQUEST", err.Error())
			return
		}
		rec, err := deps.ESign.Cosign(r.Context(), p, req)
		if err != nil {
			handleESignError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, rec)
	}))

	mux.Handle("GET /api/v1/esign", withPerm(auth.PermESignRead, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		items, err := deps.ESign.List(r.Context(), esign.ListFilter{
			EntityType: strings.TrimSpace(q.Get("entity_type")),
			EntityID:   strings.TrimSpace(q.Get("entity_id")),
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "ESIGN_READ_ERROR", "ошибка чтения электронных подписей")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"items": items,
			"total": len(items),
		})
	}))

	// Производственные маршруты Этапа 2 (Оборудование, Рецептуры MBR, Сырьё и FEFO).
	registerStage2Routes(mux, withPerm, deps)
	registerStage3Routes(mux, withPerm, deps)
	registerStage4Routes(mux, withPerm, deps)

	var handler http.Handler = mux
	handler = requestLog(logger, handler)
	handler = securityHeaders(cfg, handler)
	if cfg.Env == "dev" && strings.TrimSpace(cfg.CORSAllowedOrigin) != "" {
		handler = devCORS(cfg.CORSAllowedOrigin, handler)
	}
	return handler
}

func handleESignError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, esign.ErrFourEyesViolation):
		writeError(w, http.StatusForbidden, "FOUR_EYES_VIOLATION", err.Error())
	case errors.Is(err, esign.ErrInsufficientCosignRole):
		writeError(w, http.StatusForbidden, "INSUFFICIENT_COSIGN_ROLE", err.Error())
	case errors.Is(err, esign.ErrReAuthRequired):
		writeError(w, http.StatusUnauthorized, "REAUTH_REQUIRED", err.Error())
	case errors.Is(err, esign.ErrParentSignatureNotFound):
		writeError(w, http.StatusNotFound, "PARENT_SIGNATURE_NOT_FOUND", err.Error())
	case errors.Is(err, esign.ErrInvalidRequest):
		writeError(w, http.StatusBadRequest, "INVALID_ESIGN_REQUEST", err.Error())
	default:
		writeError(w, http.StatusInternalServerError, "ESIGN_ERROR", "внутренняя ошибка сервиса электронных подписей")
	}
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("некорректное тело JSON-запроса: %w", err)
	}
	return nil
}

func parseIntQuery(raw string, def int) int {
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	return v
}

func devCORS(allowedOrigin string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == allowedOrigin {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", allowedOrigin)
			h.Set("Vary", "Origin")
			h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Terminal-ID")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(cfg config.Config, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		if cfg.Env != "dev" {
			h.Set("Strict-Transport-Security", "max-age=63072000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

func requestLog(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		logger.Info("http_request", "method", r.Method, "path", r.URL.Path, "duration_ms", time.Since(start).Milliseconds())
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]string{
		"code":    code,
		"message": message,
	})
}
