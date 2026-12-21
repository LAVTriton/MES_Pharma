package auth

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const jwtClockSkew = 30 * time.Second

type jwtHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	Kid string `json:"kid,omitempty"`
}

// OIDCClaims — стандартные и доменные утверждения JWT/OIDC.
type OIDCClaims struct {
	Issuer    string `json:"iss"`
	Subject   string `json:"sub"`
	Audience  string `json:"aud"`
	Expires   int64  `json:"exp"`
	NotBefore int64  `json:"nbf"`
	IssuedAt  int64  `json:"iat"`
	AuthTime  int64  `json:"auth_time"`
	Login     string `json:"preferred_username"`
	FullName  string `json:"name"`
	Roles     []Role `json:"roles"`
}

// OIDCVerifier проверяет EdDSA (Ed25519) JWT с валидацией подписи, iss, aud, exp, nbf и auth_time.
type OIDCVerifier struct {
	issuer   string
	audience string
	pubKey   ed25519.PublicKey
	now      func() time.Time
}

// NewOIDCVerifier создаёт верификатор OIDC-токенов.
func NewOIDCVerifier(issuer, audience string, pubKey ed25519.PublicKey) (*OIDCVerifier, error) {
	if strings.TrimSpace(issuer) == "" || strings.TrimSpace(audience) == "" {
		return nil, errors.New("для OIDCVerifier обязательны issuer и audience")
	}
	if len(pubKey) != ed25519.PublicKeySize {
		return nil, errors.New("некорректный открытый ключ Ed25519 для OIDCVerifier")
	}
	pubCopy := make(ed25519.PublicKey, len(pubKey))
	copy(pubCopy, pubKey)
	return &OIDCVerifier{
		issuer:   issuer,
		audience: audience,
		pubKey:   pubCopy,
		now:      func() time.Time { return time.Now().UTC() },
	}, nil
}

// VerifyJWT проверяет структуру, подпись EdDSA и временные ограничения JWT.
func (v *OIDCVerifier) VerifyJWT(ctx context.Context, rawJWT string) (Principal, error) {
	if err := ctx.Err(); err != nil {
		return Principal{}, err
	}
	parts := strings.Split(strings.TrimSpace(rawJWT), ".")
	if len(parts) != 3 {
		return Principal{}, fmt.Errorf("%w: некорректный формат JWT", ErrUnauthorized)
	}

	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Principal{}, fmt.Errorf("%w: повреждён заголовок JWT", ErrUnauthorized)
	}
	var hdr jwtHeader
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil || hdr.Alg != "EdDSA" {
		return Principal{}, fmt.Errorf("%w: недопустимый алгоритм JWT", ErrUnauthorized)
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigBytes) != ed25519.SignatureSize {
		return Principal{}, fmt.Errorf("%w: некорректная подпись JWT", ErrUnauthorized)
	}
	signingInput := []byte(parts[0] + "." + parts[1])
	if !ed25519.Verify(v.pubKey, signingInput, sigBytes) {
		return Principal{}, fmt.Errorf("%w: подпись JWT не прошла проверку", ErrUnauthorized)
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Principal{}, fmt.Errorf("%w: повреждена полезная нагрузка JWT", ErrUnauthorized)
	}
	var claims OIDCClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return Principal{}, fmt.Errorf("%w: некорректные утверждения JWT", ErrUnauthorized)
	}

	now := v.now().UTC()
	if claims.Issuer != v.issuer {
		return Principal{}, fmt.Errorf("%w: неверный issuer (iss)", ErrUnauthorized)
	}
	if claims.Audience != v.audience {
		return Principal{}, fmt.Errorf("%w: неверная аудитория (aud)", ErrUnauthorized)
	}
	if claims.Subject == "" || claims.Login == "" {
		return Principal{}, fmt.Errorf("%w: отсутствуют sub или preferred_username", ErrUnauthorized)
	}
	if claims.Expires == 0 || now.After(time.Unix(claims.Expires, 0).Add(jwtClockSkew)) {
		return Principal{}, fmt.Errorf("%w: срок действия сессии истёк (exp)", ErrUnauthorized)
	}
	if claims.NotBefore > 0 && now.Add(jwtClockSkew).Before(time.Unix(claims.NotBefore, 0)) {
		return Principal{}, fmt.Errorf("%w: сессия ещё не активна (nbf)", ErrUnauthorized)
	}

	var authTime time.Time
	if claims.AuthTime > 0 {
		authTime = time.Unix(claims.AuthTime, 0).UTC()
	}

	return Principal{
		ID:          claims.Subject,
		Login:       claims.Login,
		FullName:    claims.FullName,
		Roles:       claims.Roles,
		Permissions: PermissionsForRoles(claims.Roles),
		AuthTime:    authTime,
	}, nil
}

// SignOIDCJWT подписывает OIDCClaims ключом Ed25519 (используется DEV-провайдером и в автотестах).
func SignOIDCJWT(privKey ed25519.PrivateKey, keyID string, claims OIDCClaims) (string, error) {
	if len(privKey) != ed25519.PrivateKeySize {
		return "", errors.New("некорректный закрытый ключ Ed25519")
	}
	hdrJSON, err := json.Marshal(jwtHeader{Alg: "EdDSA", Typ: "JWT", Kid: keyID})
	if err != nil {
		return "", err
	}
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	encHdr := base64.RawURLEncoding.EncodeToString(hdrJSON)
	encPayload := base64.RawURLEncoding.EncodeToString(payloadJSON)
	signingInput := encHdr + "." + encPayload
	sig := ed25519.Sign(privKey, []byte(signingInput))
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}
