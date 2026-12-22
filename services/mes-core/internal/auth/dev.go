package auth

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"
	"time"
)

// DevProvider предоставляет тестовые доменные учётные записи и выпуск JWT исключительно в средах DEV/TEST.
// В среде PROD инициализация программно заблокирована.
type DevProvider struct {
	env      string
	issuer   string
	audience string
	keyID    string
	privKey  ed25519.PrivateKey
	accounts map[string]DirectoryAccount
	order    []string
	now      func() time.Time
}

// NewDevProvider создаёт DEV-провайдер. При env == "prod" возвращает ошибку ErrDevProviderForbiddenInProd.
func NewDevProvider(env, issuer, audience, keyID string, privKey ed25519.PrivateKey) (*DevProvider, error) {
	if strings.EqualFold(strings.TrimSpace(env), "prod") {
		return nil, ErrDevProviderForbiddenInProd
	}
	if len(privKey) != ed25519.PrivateKeySize {
		return nil, errors.New("некорректный ключ Ed25519 для DEV-провайдера")
	}
	list := []DirectoryAccount{
		{ObjectGUID: "10000000-0000-4000-8000-000000000001", Login: "ivanov.op", FullName: "Иванов Алексей Петрович", Roles: []Role{RoleOperator}, Department: "Участок взвешивания и дозирования"},
		{ObjectGUID: "10000000-0000-4000-8000-000000000002", Login: "smirnova.sup", FullName: "Смирнова Елена Викторовна", Roles: []Role{RoleSupervisor}, Department: "Сменный контроль производства"},
		{ObjectGUID: "10000000-0000-4000-8000-000000000003", Login: "kuznetsov.qa", FullName: "Кузнецов Дмитрий Сергеевич", Roles: []Role{RoleQA}, Department: "Отдел обеспечения качества (QA)"},
		{ObjectGUID: "10000000-0000-4000-8000-000000000004", Login: "volkov.met", FullName: "Волков Игорь Николаевич", Roles: []Role{RoleMetrologist}, Department: "Служба метрологии и КИПиА"},
		{ObjectGUID: "10000000-0000-4000-8000-000000000005", Login: "orlova.aud", FullName: "Орлова Наталья Александровна", Roles: []Role{RoleAuditor}, Department: "Внутренний аудит GMP"},
		{ObjectGUID: "10000000-0000-4000-8000-000000000006", Login: "sokolov.adm", FullName: "Соколов Сергей Андреевич", Roles: []Role{RoleAdmin}, Department: "Служба информационных технологий"},
	}
	accounts := make(map[string]DirectoryAccount, len(list))
	order := make([]string, 0, len(list))
	for _, acc := range list {
		accounts[acc.Login] = acc
		order = append(order, acc.Login)
	}
	privCopy := make(ed25519.PrivateKey, len(privKey))
	copy(privCopy, privKey)

	return &DevProvider{
		env:      env,
		issuer:   issuer,
		audience: audience,
		keyID:    keyID,
		privKey:  privCopy,
		accounts: accounts,
		order:    order,
		now:      func() time.Time { return time.Now().UTC() },
	}, nil
}

// ListAccounts возвращает упорядоченный список доступных DEV-учётных записей.
func (d *DevProvider) ListAccounts() []DirectoryAccount {
	out := make([]DirectoryAccount, 0, len(d.order))
	for _, login := range d.order {
		out = append(out, d.accounts[login])
	}
	return out
}

// IssueJWT выпускает подписанный EdDSA JWT для выбранной DEV-учётной записи.
func (d *DevProvider) IssueJWT(login string, authTime time.Time, ttl time.Duration) (string, Principal, error) {
	if strings.EqualFold(d.env, "prod") {
		return "", Principal{}, ErrDevProviderForbiddenInProd
	}
	acc, ok := d.accounts[strings.TrimSpace(login)]
	if !ok {
		return "", Principal{}, fmt.Errorf("%w: учётная запись %q не найдена", ErrUnauthorized, login)
	}
	now := d.now().UTC()
	if authTime.IsZero() {
		authTime = now
	}
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	claims := OIDCClaims{
		Issuer:    d.issuer,
		Subject:   acc.ObjectGUID,
		Audience:  d.audience,
		IssuedAt:  now.Unix(),
		NotBefore: now.Add(-5 * time.Second).Unix(),
		Expires:   now.Add(ttl).Unix(),
		AuthTime:  authTime.UTC().Unix(),
		Login:     acc.Login,
		FullName:  acc.FullName,
		Roles:     acc.Roles,
	}
	signed, err := SignOIDCJWT(d.privKey, d.keyID, claims)
	if err != nil {
		return "", Principal{}, err
	}
	principal := Principal{
		ID:          acc.ObjectGUID,
		Login:       acc.Login,
		FullName:    acc.FullName,
		Roles:       acc.Roles,
		Permissions: PermissionsForRoles(acc.Roles),
		AuthTime:    authTime.UTC(),
	}
	return signed, principal, nil
}

// LookupAccount реализует DirectoryAuthenticator для DEV/TEST.
func (d *DevProvider) LookupAccount(ctx context.Context, login string) (DirectoryAccount, error) {
	if err := ctx.Err(); err != nil {
		return DirectoryAccount{}, err
	}
	acc, ok := d.accounts[strings.TrimSpace(login)]
	if !ok {
		return DirectoryAccount{}, fmt.Errorf("%w: учётная запись не найдена", ErrReAuthFailed)
	}
	return acc, nil
}

// VerifyReAuth проверяет подтверждение повторной аутентификации в DEV-режиме без статических паролей.
// Ожидаемый формат подтверждения в DEV: "REAUTH:<login>".
func (d *DevProvider) VerifyReAuth(ctx context.Context, login string, proof string) (DirectoryAccount, error) {
	if strings.EqualFold(d.env, "prod") {
		return DirectoryAccount{}, ErrDevProviderForbiddenInProd
	}
	acc, err := d.LookupAccount(ctx, login)
	if err != nil {
		return DirectoryAccount{}, err
	}
	expected := "REAUTH:" + acc.Login
	if strings.TrimSpace(proof) != expected {
		return DirectoryAccount{}, ErrReAuthFailed
	}
	return acc, nil
}
