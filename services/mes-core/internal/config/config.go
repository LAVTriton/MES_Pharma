// Пакет config загружает конфигурацию ядра из переменных окружения.
// Секреты не имеют значений по умолчанию и не хранятся в репозитории.
package config

import (
	"fmt"
	"os"
	"time"
)

// Config — параметры запуска MES Core.
type Config struct {
	Env             string
	ListenAddr      string
	DatabaseURL     string
	TLSCertFile     string
	TLSKeyFile      string
	ShutdownTimeout time.Duration
}

// Load читает конфигурацию из окружения и проверяет её корректность.
func Load() (Config, error) {
	c := Config{
		Env:             getenv("MES_ENV", "dev"),
		ListenAddr:      getenv("MES_LISTEN_ADDR", ":8080"),
		DatabaseURL:     os.Getenv("MES_DATABASE_URL"),
		TLSCertFile:     os.Getenv("MES_TLS_CERT_FILE"),
		TLSKeyFile:      os.Getenv("MES_TLS_KEY_FILE"),
		ShutdownTimeout: 20 * time.Second,
	}
	switch c.Env {
	case "dev", "test", "prod":
	default:
		return c, fmt.Errorf("недопустимое значение MES_ENV: %q", c.Env)
	}
	if c.Env == "prod" && (c.TLSCertFile == "" || c.TLSKeyFile == "") {
		return c, fmt.Errorf("в среде PROD обязательны MES_TLS_CERT_FILE и MES_TLS_KEY_FILE")
	}
	return c, nil
}

func getenv(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}
