// Команда integration-hub запускает изолированный шлюз корпоративных интеграций
// (ERP / SAP EWM, LIMS, сериализация и агрегация «Честный ЗНАК» / МДЛП).
// Шлюз не имеет прямого доступа к БД ядра MES.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/integration-hub/internal/hubapi"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if os.Getenv("MES_DATABASE_URL") != "" {
		logger.Error("Integration Hub не должен иметь доступа к БД ядра: удалите MES_DATABASE_URL из конфигурации")
		os.Exit(1)
	}

	cfg := hubapi.LoadConfigFromEnv()
	hubSrv, err := hubapi.NewServer(cfg)
	if err != nil {
		logger.Error("ошибка инициализации Integration Hub", "error", err)
		os.Exit(1)
	}

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           hubSrv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		logger.Info("запуск Integration Hub", "addr", cfg.ListenAddr, "env", cfg.Env, "mode", cfg.Mode)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("ошибка сервера", "error", err)
			stop()
		}
	}()
	<-ctx.Done()
	shCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shCtx)
}
