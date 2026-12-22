// Пакет gatewayapi предоставляет JSON HTTP API шлюза производственного оборудования
// для чтения стабильных показаний весов (MT-SICS / Sartorius SBI / Radwag) и печати ZPL-этикеток.
package gatewayapi

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/device-gateway/internal/printers"
	"github.com/LAVTriton/MES_Pharma/services/device-gateway/internal/scales"
)

const maxRequestBodyBytes = 1 << 20

// ScaleEndpoint описывает зарегистрированный порт весов в конфигурации шлюза (защита от SSRF).
type ScaleEndpoint struct {
	Vendor  string // sartorius | radwag
	Address string
}

// PrinterEndpoint описывает зарегистрированный принтер этикеток в конфигурации шлюза.
type PrinterEndpoint struct {
	Address           string
	TLSConfig         *tls.Config
	AllowPlaintextDev bool
}

// Config задаёт реестр доверенного оборудования шлюза.
type Config struct {
	Env      string
	Scales   map[string]ScaleEndpoint
	Printers map[string]PrinterEndpoint
}

// Server обслуживает HTTP-запросы от mes-core к производственному оборудованию.
type Server struct {
	cfg Config
}

// NewServer создаёт HTTP-обработчик шлюза.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Env == "prod" {
		for id, pr := range cfg.Printers {
			if pr.AllowPlaintextDev || pr.TLSConfig == nil {
				return nil, errors.New("в среде PROD печать без TLS запрещена для принтера " + id)
			}
		}
	}
	return &Server{cfg: cfg}, nil
}

// Handler возвращает http.Handler со всеми маршрутами шлюза.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /api/v1/scales/read", s.handleReadScale)
	mux.HandleFunc("POST /api/v1/printers/print", s.handlePrintLabel)
	return mux
}

type readScaleRequest struct {
	ScaleID   string `json:"scale_id"`
	TimeoutMs int    `json:"timeout_ms,omitempty"`
}

type readScaleResponse struct {
	ScaleID   string    `json:"scale_id"`
	Vendor    string    `json:"vendor"`
	Stable    bool      `json:"stable"`
	NetMg     int64     `json:"net_mg"`
	TareMg    int64     `json:"tare_mg"`
	GrossMg   int64     `json:"gross_mg"`
	Unit      string    `json:"unit"`
	RawFrame  string    `json:"raw_frame"`
	Timestamp time.Time `json:"timestamp"`
}

type printLabelRequest struct {
	PrinterID  string `json:"printer_id"`
	JobID      string `json:"job_id"`
	TemplateID string `json:"template_id,omitempty"`
	Language   string `json:"language"`
	Payload    string `json:"payload"`
	Reprint    bool   `json:"reprint,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

type printLabelResponse struct {
	JobID     string    `json:"job_id"`
	PrinterID string    `json:"printer_id"`
	Language  string    `json:"language"`
	Bytes     int       `json:"bytes"`
	PrintedAt time.Time `json:"printed_at"`
}

func (s *Server) handleReadScale(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	var req readScaleRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_json", "message": "некорректный JSON-запрос"})
		return
	}
	scaleID := strings.TrimSpace(req.ScaleID)
	ep, ok := s.cfg.Scales[scaleID]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "scale_not_found", "message": "весы не зарегистрированы в конфигурации шлюза"})
		return
	}

	var drv scales.ScaleDriver
	if strings.EqualFold(ep.Vendor, "radwag") {
		drv = scales.NewRadwagDriver(scaleID)
	} else {
		drv = scales.NewSartoriusDriver(scaleID)
	}
	if err := drv.Connect(r.Context(), ep.Address); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "scale_unreachable", "message": err.Error()})
		return
	}
	defer func() { _ = drv.Close() }()

	timeout := 3 * time.Second
	if req.TimeoutMs > 0 && req.TimeoutMs <= 15000 {
		timeout = time.Duration(req.TimeoutMs) * time.Millisecond
	}
	reading, err := drv.ReadStable(r.Context(), timeout)
	if errors.Is(err, scales.ErrUnstable) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":     "scale_unstable",
			"message":   err.Error(),
			"stable":    false,
			"raw_frame": string(reading.RawFrame),
		})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "scale_read_failed", "message": err.Error()})
		return
	}

	netMg, err := scales.ToMilligrams(reading.Net, reading.Unit)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "unsupported_unit", "message": err.Error()})
		return
	}
	tareMg, err := scales.ToMilligrams(reading.Tare, reading.Unit)
	if err != nil {
		tareMg = 0
	}
	grossMg := netMg + tareMg

	writeJSON(w, http.StatusOK, readScaleResponse{
		ScaleID:   scaleID,
		Vendor:    drv.Vendor(),
		Stable:    reading.Stable,
		NetMg:     netMg,
		TareMg:    tareMg,
		GrossMg:   grossMg,
		Unit:      reading.Unit,
		RawFrame:  string(reading.RawFrame),
		Timestamp: reading.Timestamp,
	})
}

func (s *Server) handlePrintLabel(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	var req printLabelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_json", "message": "некорректный JSON-запрос"})
		return
	}
	printerID := strings.TrimSpace(req.PrinterID)
	ep, ok := s.cfg.Printers[printerID]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "printer_not_found", "message": "принтер этикеток не зарегистрирован в конфигурации шлюза"})
		return
	}
	lang := printers.Language(strings.ToUpper(strings.TrimSpace(req.Language)))
	if lang == "" {
		lang = printers.ZPL
	}
	job := printers.LabelJob{
		JobID:      strings.TrimSpace(req.JobID),
		TemplateID: strings.TrimSpace(req.TemplateID),
		Language:   lang,
		Payload:    []byte(req.Payload),
		Reprint:    req.Reprint,
		Reason:     strings.TrimSpace(req.Reason),
	}
	if err := job.Validate(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_label_job", "message": err.Error()})
		return
	}

	allowPlain := ep.AllowPlaintextDev && s.cfg.Env != "prod"
	pr := printers.NewTCPPrinter(allowPlain)
	if err := pr.Connect(r.Context(), ep.Address, ep.TLSConfig); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "printer_unreachable", "message": err.Error()})
		return
	}
	defer func() { _ = pr.Close() }()

	if err := pr.Print(r.Context(), job); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "print_failed", "message": err.Error()})
		return
	}

	writeJSON(w, http.StatusOK, printLabelResponse{
		JobID:     job.JobID,
		PrinterID: printerID,
		Language:  string(job.Language),
		Bytes:     len(job.Payload),
		PrintedAt: time.Now().UTC(),
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
