// Команда mes-core запускает HTTP-сервер ядра MES_Pharma.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/config"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/httpapi"
)

func runHealthcheck() int {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://127.0.0.1:8080/healthz")
	if err != nil {
		return 1
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

func main() {
	hc := flag.Bool("healthcheck", false, "выполнить локальную проверку /healthz и завершить процесс")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg, err := config.Load()
	if err != nil {
		logger.Error("некорректная конфигурация", "error", err)
		os.Exit(1)
	}
	if *hc {
		os.Exit(runHealthcheck())
	}

	deps, err := httpapi.BuildDependencies(cfg)
	if err != nil {
		logger.Error("ошибка инициализации подсистемы безопасности MES Core", "error", err)
		os.Exit(1)
	}
	defer deps.Close()

	handler := httpapi.NewRouter(cfg, logger, deps)

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           handler,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS13},
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 16,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		logger.Info("запуск MES Core", "addr", cfg.ListenAddr, "env", cfg.Env, "db_enabled", deps.PGStore != nil)
		var serveErr error
		if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
			serveErr = srv.ListenAndServeTLS(cfg.TLSCertFile, cfg.TLSKeyFile)
		} else {
			serveErr = srv.ListenAndServe()
		}
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			logger.Error("ошибка HTTP-сервера", "error", serveErr)
			stop()
		}
	}()

	<-ctx.Done()
	logger.Info("получен сигнал завершения, выполняется корректная остановка")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("ошибка корректной остановки", "error", err)
		os.Exit(1)
	}
	logger.Info("MES Core остановлен")
}
