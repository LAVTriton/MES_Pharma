// Команда integration-hub запускает изолированный шлюз корпоративных интеграций (SAP ERP, SAP EWM, PharmTrace).
// Шлюз не имеет прямого доступа к БД ядра MES: обмен заданиями выполняется только по gRPC over mTLS (8444/TCP).
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if os.Getenv("MES_DATABASE_URL") != "" {
		logger.Error("Integration Hub не должен иметь доступа к БД ядра: удалите MES_DATABASE_URL из конфигурации")
		os.Exit(1)
	}
	addr := os.Getenv("HUB_HEALTH_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8092"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		logger.Info("запуск Integration Hub", "health_addr", addr)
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
