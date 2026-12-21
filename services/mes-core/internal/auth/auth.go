// Пакет auth реализует аутентификацию OIDC/Windows AD, матрицу RBAC GMP
// и DEV-провайдер учётных записей с программным запретом в среде PROD.
package auth

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrUnauthorized возвращается при отсутствии или недействительности учётных данных.
	ErrUnauthorized = errors.New("аутентификация не пройдена")
	// ErrForbidden возвращается при отсутствии требуемого разрешения RBAC.
	ErrForbidden = errors.New("недостаточно прав для выполнения операции")
	// ErrDevProviderForbiddenInProd возвращается при попытке активации DEV-провайдера в PROD.
	ErrDevProviderForbiddenInProd = errors.New("DEV-провайдер учётных записей программно запрещён в среде PROD")
	// ErrReAuthFailed возвращается при неуспешной повторной аутентификации в каталоге AD/LDAPS.
	ErrReAuthFailed = errors.New("повторная аутентификация в каталоге пользователей не пройдена")
)

// Principal — аутентифицированный субъект (сотрудник домена Windows AD / OIDC).
type Principal struct {
	ID          string       `json:"id"`
	Login       string       `json:"login"`
	FullName    string       `json:"full_name"`
	Roles       []Role       `json:"roles"`
	Permissions []Permission `json:"permissions"`
	AuthTime    time.Time    `json:"auth_time"`
	TerminalID  string       `json:"terminal_id"`
	ClientIP    string       `json:"client_ip"`
}

// PrimaryRole возвращает первую назначенную роль субъекта или "unknown".
func (p Principal) PrimaryRole() Role {
	if len(p.Roles) == 0 {
		return Role("unknown")
	}
	return p.Roles[0]
}

// DirectoryAccount — описание учётной записи из каталога Windows AD (LDAPS).
type DirectoryAccount struct {
	ObjectGUID string `json:"id"`
	Login      string `json:"login"`
	FullName   string `json:"full_name"`
	Roles      []Role `json:"roles"`
	Department string `json:"department"`
}

// TokenVerifier проверяет JWT/OIDC и возвращает Principal.
type TokenVerifier interface {
	VerifyJWT(ctx context.Context, rawJWT string) (Principal, error)
}

// DirectoryAuthenticator — интерфейс проверки повторной аутентификации и групп в Windows AD по LDAPS.
type DirectoryAuthenticator interface {
	VerifyReAuth(ctx context.Context, login string, proof string) (DirectoryAccount, error)
	LookupAccount(ctx context.Context, login string) (DirectoryAccount, error)
}
