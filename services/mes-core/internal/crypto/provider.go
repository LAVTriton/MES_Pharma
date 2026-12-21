// Пакет crypto реализует Crypto Provider Interface с заделом под ГОСТ Р 34.10-2012 / 34.11-2012.
package crypto

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
)

// Идентификаторы криптографических алгоритмов платформы.
const (
	AlgEd25519SHA256     = "ED25519+SHA-256"
	AlgVaultTransit      = "VAULT-TRANSIT+SHA-256"
	AlgGOST3410_2012_256 = "GOST-R-34.10-2012-256+GOST-R-34.11-2012-256"
)

// ErrInvalidSignature возвращается при несоответствии криптографической подписи.
var ErrInvalidSignature = errors.New("криптографическая подпись недействительна")

// Provider — единый интерфейс криптографических операций платформы MES_Pharma.
// Позволяет подключать локальный провайдер Ed25519 (DEV/TEST), HashiCorp Vault Transit (PROD)
// и сертифицированные провайдеры ГОСТ Р 34.10-2012 / 34.11-2012 без изменения бизнес-логики.
type Provider interface {
	ProviderID() string
	Algorithm() string
	KeyVersion() string
	HashSHA256(data []byte) string
	Sign(ctx context.Context, payload []byte) ([]byte, error)
	Verify(ctx context.Context, payload, sig []byte) error
}

// HashSHA256Hex вычисляет хеш SHA-256 и возвращает его в нижнем регистре (64 hex-символа).
func HashSHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Ed25519Provider — локальный криптопровайдер на базе crypto/ed25519 для DEV/TEST и автономных тестов.
type Ed25519Provider struct {
	providerID string
	keyVersion string
	priv       ed25519.PrivateKey
	pub        ed25519.PublicKey
}

// NewEphemeralEd25519Provider генерирует эфемерную ключевую пару Ed25519 в памяти с помощью crypto/rand.
func NewEphemeralEd25519Provider(keyVersion string) (*Ed25519Provider, error) {
	if keyVersion == "" {
		keyVersion = "v1"
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("генерация эфемерного ключа Ed25519: %w", err)
	}
	return &Ed25519Provider{
		providerID: "local-ed25519",
		keyVersion: keyVersion,
		priv:       priv,
		pub:        pub,
	}, nil
}

// NewEd25519ProviderFromBase64 создаёт провайдер из base64-кодированного 32-байтного seed или 64-байтного ключа.
func NewEd25519ProviderFromBase64(b64Key, keyVersion string) (*Ed25519Provider, error) {
	if keyVersion == "" {
		keyVersion = "v1"
	}
	raw, err := base64.StdEncoding.DecodeString(b64Key)
	if err != nil {
		return nil, fmt.Errorf("декодирование ключа Ed25519: %w", err)
	}
	var priv ed25519.PrivateKey
	switch len(raw) {
	case ed25519.SeedSize:
		priv = ed25519.NewKeyFromSeed(raw)
	case ed25519.PrivateKeySize:
		priv = ed25519.PrivateKey(raw)
	default:
		return nil, fmt.Errorf("некорректная длина ключа Ed25519: %d байт", len(raw))
	}
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("не удалось извлечь открытый ключ Ed25519")
	}
	return &Ed25519Provider{
		providerID: "local-ed25519",
		keyVersion: keyVersion,
		priv:       priv,
		pub:        pub,
	}, nil
}

// ProviderID возвращает идентификатор провайдера.
func (p *Ed25519Provider) ProviderID() string { return p.providerID }

// Algorithm возвращает алгоритм подписи и хеширования.
func (p *Ed25519Provider) Algorithm() string { return AlgEd25519SHA256 }

// KeyVersion возвращает версию используемого ключа.
func (p *Ed25519Provider) KeyVersion() string { return p.keyVersion }

// PublicKey возвращает открытый ключ Ed25519.
func (p *Ed25519Provider) PublicKey() ed25519.PublicKey {
	out := make(ed25519.PublicKey, len(p.pub))
	copy(out, p.pub)
	return out
}

// PrivateKey возвращает копию закрытого ключа Ed25519 (для локальной подписи JWT в DEV/TEST).
func (p *Ed25519Provider) PrivateKey() ed25519.PrivateKey {
	out := make(ed25519.PrivateKey, len(p.priv))
	copy(out, p.priv)
	return out
}

// HashSHA256 вычисляет SHA-256 в hex-представлении.
func (p *Ed25519Provider) HashSHA256(data []byte) string {
	return HashSHA256Hex(data)
}

// Sign подписывает данные ключом Ed25519.
func (p *Ed25519Provider) Sign(ctx context.Context, payload []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return ed25519.Sign(p.priv, payload), nil
}

// Verify проверяет подпись Ed25519.
func (p *Ed25519Provider) Verify(ctx context.Context, payload, sig []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(sig) != ed25519.SignatureSize || !ed25519.Verify(p.pub, payload, sig) {
		return ErrInvalidSignature
	}
	return nil
}
