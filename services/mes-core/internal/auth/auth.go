// Пакет auth определяет контракты доменной аутентификации и электронной подписи
// (OIDC IdP поверх Windows AD, повторная аутентификация по 21 CFR Part 11).
package auth

import (
	"context"
	"errors"
	"time"
)

// Principal — аутентифицированный пользователь домена.
type Principal struct {
	ObjectGUID     string
	SAMAccountName string
	DisplayName    string
	Roles          []string
	TerminalID     string
	ClientIP       string
}

// SignatureMeaning — значение электронной подписи.
type SignatureMeaning string

const (
	MeaningPerformed SignatureMeaning = "PERFORMED"
	MeaningVerified  SignatureMeaning = "VERIFIED"
	MeaningApproved  SignatureMeaning = "APPROVED"
)

// ElectronicSignature — зафиксированная электронная подпись.
type ElectronicSignature struct {
	Signer   Principal
	Meaning  SignatureMeaning
	Reason   string
	SignedAt time.Time
}

// ErrSameSigner — нарушение правила «четыре глаза».
var ErrSameSigner = errors.New("вторая подпись должна быть выполнена другим пользователем")

// Authenticator проверяет сессионные токены OIDC IdP.
type Authenticator interface {
	Authenticate(ctx context.Context, bearerToken string) (Principal, error)
}

// ReAuthenticator выполняет повторную аутентификацию для электронной подписи (prompt=login).
type ReAuthenticator interface {
	ReAuthenticate(ctx context.Context, principal Principal, proof string) error
}

// CheckFourEyes проверяет, что две подписи выполнены разными пользователями.
func CheckFourEyes(first, second ElectronicSignature) error {
	if first.Signer.ObjectGUID == "" || first.Signer.ObjectGUID == second.Signer.ObjectGUID {
		return ErrSameSigner
	}
	return nil
}
