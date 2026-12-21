// Команда device-gateway запускает шлюз производственного оборудования.
// Взаимодействие с ядром выполняется по gRPC over mTLS (8443/TCP) — реализуется на Этапе 3.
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
	addr := os.Getenv("GW_HEALTH_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8091"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		logger.Info("запуск шлюза оборудования", "health_addr", addr, "failure_policy_wd", "fail-closed")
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
