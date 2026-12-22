// Команда device-gateway запускает шлюз производственного оборудования (весы MT-SICS/SBI и принтеры ZPL).
// Шлюз не имеет прямого доступа к БД ядра MES.
package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/device-gateway/internal/gatewayapi"
	"github.com/LAVTriton/MES_Pharma/services/device-gateway/internal/printers"
)

// ErrDatabaseAccessForbidden возвращается при попытке передать шлюзу оборудования строку подключения к БД ядра.
var ErrDatabaseAccessForbidden = errors.New("Device Gateway не должен иметь доступа к БД ядра: удалите MES_DATABASE_URL из конфигурации")

func getenv(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

// validateGatewayEnv проверяет соблюдение архитектурной изоляции шлюза от базы данных ядра MES.
func validateGatewayEnv() error {
	if strings.TrimSpace(os.Getenv("MES_DATABASE_URL")) != "" {
		return ErrDatabaseAccessForbidden
	}
	return nil
}

func main() {
	hc := flag.Bool("healthcheck", false, "проверка /healthz шлюза")
	flag.Parse()
	if *hc {
		c := &http.Client{Timeout: 3 * time.Second}
		resp, err := c.Get("http://127.0.0.1:8091/healthz")
		if err != nil || resp.StatusCode != http.StatusOK {
			os.Exit(1)
		}
		_ = resp.Body.Close()
		os.Exit(0)
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := validateGatewayEnv(); err != nil {
		logger.Error("нарушение политики изоляции шлюза оборудования", "error", err)
		os.Exit(1)
	}

	env := getenv("MES_ENV", "dev")
	addr := getenv("GW_HEALTH_ADDR", "127.0.0.1:8091")

	scaleID := getenv("GW_SCALE_ID", "SC-01")
	scaleAddr := getenv("GW_SCALE_ADDR", "127.0.0.1:4001")
	scaleVendor := getenv("GW_SCALE_VENDOR", "sartorius")

	printerID := getenv("GW_PRINTER_ID", "PR-01")
	printerAddr := getenv("GW_PRINTER_ADDR", "127.0.0.1:9143")
	allowPlain := env != "prod" && os.Getenv("GW_ALLOW_PLAINTEXT_PRINTER") == "true"

	printerEP := gatewayapi.PrinterEndpoint{
		Address:           printerAddr,
		AllowPlaintextDev: allowPlain,
	}
	if !allowPlain {
		printerEP.TLSConfig = printers.MinTLSConfig()
	}

	gw, err := gatewayapi.NewServer(gatewayapi.Config{
		Env: env,
		Scales: map[string]gatewayapi.ScaleEndpoint{
			scaleID: {Vendor: scaleVendor, Address: scaleAddr},
		},
		Printers: map[string]gatewayapi.PrinterEndpoint{
			printerID: printerEP,
		},
	})
	if err != nil {
		logger.Error("ошибка инициализации шлюза оборудования", "error", err)
		os.Exit(2)
	}

	srv := &http.Server{
		Addr:              addr,
		Handler:           gw.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		logger.Info("запуск шлюза оборудования", "addr", addr, "env", env, "failure_policy_wd", "fail-closed")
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
