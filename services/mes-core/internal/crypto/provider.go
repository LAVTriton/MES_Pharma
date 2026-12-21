// Пакет crypto — Crypto Provider Interface с заделом под ГОСТ Р 34.10-2012 / 34.11-2012.
package crypto

import (
	"context"
	"crypto/sha256"
)

// Algorithm — идентификатор криптографического набора.
type Algorithm string

const (
	AlgSHA256       Algorithm = "SHA-256"
	AlgGOSTStreebog Algorithm = "GOST-R-34.11-2012-256"
)

// CryptoProvider — абстракция криптографических операций платформы.
type CryptoProvider interface {
	Algorithm() Algorithm
	Hash(data []byte) ([]byte, error)
	// Sign выполняет подпись ключом во внешнем хранилище (Vault Transit / HSM).
	Sign(ctx context.Context, keyID string, digest []byte) ([]byte, error)
	Verify(ctx context.Context, keyID string, digest, signature []byte) error
}

// StdHash — реализация хеширования по умолчанию (SHA-256).
func StdHash(data []byte) []byte {
	s := sha256.Sum256(data)
	return s[:]
}
