// Команда simulators запускает эмуляторы производственного оборудования (весы, сканер, принтер).
// Эмуляторы предназначены исключительно для сред DEV и TEST; запуск в PROD запрещён программно.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/device-simulators/internal/printersim"
	"github.com/LAVTriton/MES_Pharma/services/device-simulators/internal/scalesim"
	"github.com/LAVTriton/MES_Pharma/services/device-simulators/internal/scannersim"
)

// ErrProdForbidden — попытка запуска эмуляторов в промышленной среде.
var ErrProdForbidden = errors.New("эмуляторы оборудования запрещены в среде PROD")

// CheckEnvironment проверяет допустимость среды для запуска эмуляторов.
func CheckEnvironment(env string) error {
	switch env {
	case "dev", "test":
		return nil
	default:
		return fmt.Errorf("%w (MES_ENV=%q)", ErrProdForbidden, env)
	}
}

func getenv(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func main() {
	hc := flag.Bool("healthcheck", false, "проверка доступности эмулятора весов")
	flag.Parse()
	if *hc {
		conn, err := net.DialTimeout("tcp", "127.0.0.1:4001", 2*time.Second)
		if err != nil {
			os.Exit(1)
		}
		_ = conn.Close()
		os.Exit(0)
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	env := os.Getenv("MES_ENV")
	if err := CheckEnvironment(env); err != nil {
		logger.Error("запуск отклонён", "error", err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	jobsDir := getenv("SIM_PRINT_JOBS_DIR", "./var/print-jobs")
	errs := make(chan error, 3)

	scale := scalesim.New(getenv("SIM_SCALE_ADDR", ":4001"), scalesim.Vendor(getenv("SIM_SCALE_VENDOR", "sartorius")), logger)
	printer := printersim.New(getenv("SIM_PRINTER_ADDR", ":9143"), jobsDir, logger)
	scanner := scannersim.New(getenv("SIM_SCANNER_ADDR", ":4101"), logger)

	go func() { errs <- scale.Run(ctx) }()
	go func() { errs <- printer.Run(ctx) }()
	go func() { errs <- scanner.Run(ctx) }()

	logger.Info("эмуляторы запущены", "env", env)
	select {
	case <-ctx.Done():
	case err := <-errs:
		if err != nil {
			logger.Error("ошибка эмулятора", "error", err)
		}
	}
	_ = scannersim.SampleCodes // доступ к образцам кодов для автотестов
}
