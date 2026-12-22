// Пакет config загружает конфигурацию ядра из переменных окружения.
// Секреты не имеют значений по умолчанию и не хранятся в репозитории.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config — параметры запуска MES Core.
type Config struct {
	Env               string
	ListenAddr        string
	DatabaseURL       string
	TLSCertFile       string
	TLSKeyFile        string
	CORSAllowedOrigin string
	CryptoProvider    string
	CryptoKeyB64      string
	CryptoKeyVersion  string
	VaultAddr         string
	VaultKeyName      string
	VaultAuthValue    string
	OIDCIssuer        string
	OIDCAudience      string
	ReAuthMaxAge      time.Duration
	SyslogAddr        string
	DeviceGatewayURL  string
	IntegrationHubURL string
	IntegrationMode   string
	ShutdownTimeout   time.Duration
}

// Load читает конфигурацию из окружения и проверяет её корректность.
func Load() (Config, error) {
	env := getenv("MES_ENV", "dev")
	reAuthSec := 120
	if raw := os.Getenv("MES_REAUTH_MAX_AGE_SECONDS"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			return Config{}, fmt.Errorf("недопустимое значение MES_REAUTH_MAX_AGE_SECONDS: %q", raw)
		}
		reAuthSec = v
	}

	defaultCORS := ""
	if env == "dev" {
		defaultCORS = "http://localhost:5173"
	}

	c := Config{
		Env:               env,
		ListenAddr:        getenv("MES_LISTEN_ADDR", ":8080"),
		DatabaseURL:       os.Getenv("MES_DATABASE_URL"),
		TLSCertFile:       os.Getenv("MES_TLS_CERT_FILE"),
		TLSKeyFile:        os.Getenv("MES_TLS_KEY_FILE"),
		CORSAllowedOrigin: getenv("MES_CORS_ALLOWED_ORIGIN", defaultCORS),
		CryptoProvider:    getenv("MES_CRYPTO_PROVIDER", "ed25519"),
		CryptoKeyB64:      os.Getenv("MES_CRYPTO_ED25519_KEY_B64"),
		CryptoKeyVersion:  getenv("MES_CRYPTO_KEY_VERSION", "v1"),
		VaultAddr:         os.Getenv("MES_VAULT_ADDR"),
		VaultKeyName:      getenv("MES_VAULT_KEY_NAME", "mes-audit"),
		VaultAuthValue:    os.Getenv("MES_VAULT_TOKEN"),
		OIDCIssuer:        getenv("MES_OIDC_ISSUER", "https://idp.mes.local"),
		OIDCAudience:      getenv("MES_OIDC_AUDIENCE", "mes-core"),
		ReAuthMaxAge:      time.Duration(reAuthSec) * time.Second,
		SyslogAddr:        os.Getenv("MES_SYSLOG_ADDR"),
		DeviceGatewayURL:  os.Getenv("MES_DEVICE_GATEWAY_URL"),
		IntegrationHubURL: strings.TrimSpace(os.Getenv("MES_INTEGRATION_HUB_URL")),
		IntegrationMode:   strings.ToUpper(strings.TrimSpace(os.Getenv("MES_INTEGRATION_MODE"))),
		ShutdownTimeout:   20 * time.Second,
	}

	switch c.Env {
	case "dev", "test", "prod":
	default:
		return c, fmt.Errorf("недопустимое значение MES_ENV: %q", c.Env)
	}
	if c.Env == "prod" && (c.TLSCertFile == "" || c.TLSKeyFile == "") {
		return c, fmt.Errorf("в среде PROD обязательны MES_TLS_CERT_FILE и MES_TLS_KEY_FILE")
	}
	if c.Env == "prod" && c.IntegrationMode == "SIMULATOR" {
		return c, fmt.Errorf("в среде PROD программно запрещён режим MES_INTEGRATION_MODE=SIMULATOR")
	}
	return c, nil
}

func getenv(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}
