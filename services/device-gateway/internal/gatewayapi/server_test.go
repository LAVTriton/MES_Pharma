package gatewayapi

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func startFakeScaleTCP(t *testing.T, frame string) (string, func(string)) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen scale: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var mu sync.Mutex
	current := frame
	setFrame := func(f string) {
		mu.Lock()
		current = f
		mu.Unlock()
	}

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				sc := bufio.NewScanner(c)
				for sc.Scan() {
					mu.Lock()
					out := current
					mu.Unlock()
					_, _ = c.Write([]byte(out))
				}
			}(conn)
		}
	}()
	return ln.Addr().String(), setFrame
}

func startFakePrinterTCP(t *testing.T) (string, chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen printer: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	received := make(chan string, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				b, _ := io.ReadAll(io.LimitReader(c, 1<<20))
				received <- string(b)
			}(conn)
		}
	}()
	return ln.Addr().String(), received
}

func TestGatewayScaleAndPrinterIntegration(t *testing.T) {
	scaleAddr, setFrame := startFakeScaleTCP(t, "SI S      125.50 g   \r\n")
	printerAddr, printed := startFakePrinterTCP(t)

	srv, err := NewServer(Config{
		Env: "test",
		Scales: map[string]ScaleEndpoint{
			"SC-01": {Vendor: "radwag", Address: scaleAddr},
		},
		Printers: map[string]PrinterEndpoint{
			"PR-01": {Address: printerAddr, AllowPlaintextDev: true},
		},
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Стабильное чтение показания MT-SICS (125.50 g == 125500 mg)
	resp, err := ts.Client().Post(ts.URL+"/api/v1/scales/read", "application/json", bytes.NewBufferString(`{"scale_id":"SC-01"}`))
	if err != nil {
		t.Fatalf("POST /scales/read: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ожидался HTTP 200, получен %d", resp.StatusCode)
	}
	var sr readScaleResponse
	if err := json.NewDecoder(resp.Body).Decode(&sr); err != nil {
		t.Fatalf("decode scale response: %v", err)
	}
	if !sr.Stable || sr.NetMg != 125500 || sr.Unit != "g" {
		t.Fatalf("неожиданное показание весов: %+v", sr)
	}

	// 2. Отклонение нестабильного показания (409 Conflict)
	setFrame("SI U      125.50 g   \r\n")
	respUnstable, err := ts.Client().Post(ts.URL+"/api/v1/scales/read", "application/json", bytes.NewBufferString(`{"scale_id":"SC-01"}`))
	if err != nil {
		t.Fatalf("POST unstable: %v", err)
	}
	_ = respUnstable.Body.Close()
	if respUnstable.StatusCode != http.StatusConflict {
		t.Fatalf("ожидался HTTP 409 для нестабильного веса, получен %d", respUnstable.StatusCode)
	}

	// 3. Печать этикетки ZPL
	zpl := "^XA^FO50,50^FDLOT-2026-01^FS^XZ"
	body, _ := json.Marshal(printLabelRequest{
		PrinterID: "PR-01",
		JobID:     "JOB-001",
		Language:  "ZPL",
		Payload:   zpl,
	})
	respPrint, err := ts.Client().Post(ts.URL+"/api/v1/printers/print", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /printers/print: %v", err)
	}
	_ = respPrint.Body.Close()
	if respPrint.StatusCode != http.StatusOK {
		t.Fatalf("ожидался HTTP 200 при печати, получен %d", respPrint.StatusCode)
	}
	gotZPL := <-printed
	if !strings.Contains(gotZPL, "LOT-2026-01") {
		t.Fatalf("принтер получил некорректный ZPL: %q", gotZPL)
	}

	// 4. В PROD запрещён принтер без TLS
	if _, err := NewServer(Config{
		Env: "prod",
		Printers: map[string]PrinterEndpoint{
			"PR-01": {Address: printerAddr, AllowPlaintextDev: true},
		},
	}); err == nil {
		t.Fatal("ожидалась ошибка запуска шлюза без TLS в PROD")
	}
}
