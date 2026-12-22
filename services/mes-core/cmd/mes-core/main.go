// Команда mes-core запускает HTTP-сервер ядра MES_Pharma.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/config"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/httpapi"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg, err := config.Load()
	if err != nil {
		logger.Error("некорректная конфигурация", "error", err)
		os.Exit(1)
	}

	handler, err := httpapi.BuildRouter(cfg, logger)
	if err != nil {
		logger.Error("ошибка инициализации подсистемы безопасности MES Core", "error", err)
		os.Exit(1)
	}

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
		logger.Info("запуск MES Core", "addr", cfg.ListenAddr, "env", cfg.Env)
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
