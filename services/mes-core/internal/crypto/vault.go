package crypto

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxVaultResponseBytes = 1 << 20 // 1 MiB

// VaultConfig задаёт параметры подключения к HashiCorp Vault Transit Engine (среда PROD).
type VaultConfig struct {
	BaseURL    string
	KeyName    string
	KeyVersion string
	AuthValue  string
	Timeout    time.Duration
	TLSConfig  *tls.Config
}

// VaultTransitProvider — HTTP-адаптер для HashiCorp Vault Transit (/v1/transit/sign, /v1/transit/verify).
type VaultTransitProvider struct {
	baseURL    string
	keyName    string
	keyVersion string
	authValue  string
	client     *http.Client
}

// NewVaultTransitProvider создаёт адаптер Vault Transit с обязательным TLS 1.3 и явными таймаутами.
func NewVaultTransitProvider(cfg VaultConfig) (*VaultTransitProvider, error) {
	parsed, err := url.Parse(strings.TrimSpace(cfg.BaseURL))
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return nil, errors.New("Vault Transit требует корректный HTTPS URL (TLS 1.3)")
	}
	if strings.TrimSpace(cfg.KeyName) == "" {
		return nil, errors.New("не указано имя ключа Vault Transit")
	}
	if strings.TrimSpace(cfg.AuthValue) == "" {
		return nil, errors.New("не указан аутентификационный заголовок Vault")
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	keyVersion := cfg.KeyVersion
	if keyVersion == "" {
		keyVersion = "v1"
	}

	var tlsCfg *tls.Config
	if cfg.TLSConfig != nil {
		tlsCfg = cfg.TLSConfig.Clone()
		tlsCfg.MinVersion = tls.VersionTLS13
	} else {
		tlsCfg = &tls.Config{
			MinVersion: tls.VersionTLS13,
		}
	}

	transport := &http.Transport{
		TLSClientConfig:       tlsCfg,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: timeout,
		IdleConnTimeout:       30 * time.Second,
	}

	return &VaultTransitProvider{
		baseURL:    strings.TrimRight(parsed.String(), "/"),
		keyName:    cfg.KeyName,
		keyVersion: keyVersion,
		authValue:  cfg.AuthValue,
		client: &http.Client{
			Timeout:   timeout,
			Transport: transport,
		},
	}, nil
}

// ProviderID возвращает идентификатор провайдера.
func (v *VaultTransitProvider) ProviderID() string { return "vault-transit" }

// Algorithm возвращает алгоритм подписи и хеширования.
func (v *VaultTransitProvider) Algorithm() string { return AlgVaultTransit }

// KeyVersion возвращает версию ключа.
func (v *VaultTransitProvider) KeyVersion() string { return v.keyVersion }

// HashSHA256 вычисляет SHA-256 в hex-представлении.
func (v *VaultTransitProvider) HashSHA256(data []byte) string {
	return HashSHA256Hex(data)
}

type vaultSignReq struct {
	Input string `json:"input"`
}

type vaultSignResp struct {
	Data struct {
		Signature  string `json:"signature"`
		KeyVersion int    `json:"key_version"`
	} `json:"data"`
}

type vaultVerifyReq struct {
	Input     string `json:"input"`
	Signature string `json:"signature"`
}

type vaultVerifyResp struct {
	Data struct {
		Valid bool `json:"valid"`
	} `json:"data"`
}

// Sign отправляет данные на подпись в /v1/transit/sign/<key>.
func (v *VaultTransitProvider) Sign(ctx context.Context, payload []byte) ([]byte, error) {
	endpoint := v.baseURL + "/v1/transit/sign/" + url.PathEscape(v.keyName)
	body, err := json.Marshal(vaultSignReq{
		Input: base64.StdEncoding.EncodeToString(payload),
	})
	if err != nil {
		return nil, fmt.Errorf("сериализация запроса Vault sign: %w", err)
	}

	var resp vaultSignResp
	if err := v.doRequest(ctx, endpoint, body, &resp); err != nil {
		return nil, err
	}
	if resp.Data.Signature == "" {
		return nil, errors.New("Vault Transit вернул пустую подпись")
	}
	return []byte(resp.Data.Signature), nil
}

// Verify проверяет подпись через /v1/transit/verify/<key>.
func (v *VaultTransitProvider) Verify(ctx context.Context, payload, sig []byte) error {
	if len(sig) == 0 {
		return ErrInvalidSignature
	}
	endpoint := v.baseURL + "/v1/transit/verify/" + url.PathEscape(v.keyName)
	body, err := json.Marshal(vaultVerifyReq{
		Input:     base64.StdEncoding.EncodeToString(payload),
		Signature: string(sig),
	})
	if err != nil {
		return fmt.Errorf("сериализация запроса Vault verify: %w", err)
	}

	var resp vaultVerifyResp
	if err := v.doRequest(ctx, endpoint, body, &resp); err != nil {
		return err
	}
	if !resp.Data.Valid {
		return ErrInvalidSignature
	}
	return nil
}

func (v *VaultTransitProvider) doRequest(ctx context.Context, endpoint string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("формирование запроса к Vault: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Vault-Token", v.authValue)

	resp, err := v.client.Do(req)
	if err != nil {
		return fmt.Errorf("обращение к Vault Transit: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxVaultResponseBytes))
	if err != nil {
		return fmt.Errorf("чтение ответа Vault Transit: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Vault Transit вернул статус %d", resp.StatusCode)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("разбор ответа Vault Transit: %w", err)
	}
	return nil
}
