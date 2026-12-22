package esign

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/auth"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/crypto"
)

func setupESignTest(t *testing.T) (*Service, *audit.Service, *auth.DevProvider) {
	t.Helper()
	provider, err := crypto.NewEphemeralEd25519Provider("v1")
	if err != nil {
		t.Fatal(err)
	}
	auditSvc, err := audit.NewService(audit.NewMemoryRepository(), provider, audit.NoopAnchorSink{})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := auth.NewDevProvider("test", "https://idp.mes.local", "mes-core", "v1", provider.PrivateKey())
	if err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(provider, auditSvc, dev, 120*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return svc, auditSvc, dev
}

// TestOQ04_ReAuthAndMandatoryAttributes проверяет требования GAMP 5 OQ-04:
// обязательность повторной аутентификации, meaning и отказ при просроченном auth_time.
func TestOQ04_ReAuthAndMandatoryAttributes(t *testing.T) {
	svc, auditSvc, _ := setupESignTest(t)
	ctx := context.Background()

	opFresh := auth.Principal{
		ID:       "10000000-0000-4000-8000-000000000001",
		Login:    "ivanov.op",
		FullName: "Иванов Алексей Петрович",
		Roles:    []auth.Role{auth.RoleOperator},
		AuthTime: time.Now().UTC(),
	}

	// Отказ при отсутствии meaning.
	if _, err := svc.Sign(ctx, opFresh, SignRequest{
		EntityType:      "weigh_step",
		EntityID:        "WD-01",
		Reason:          "Фиксация веса",
		Payload:         "net=10.500kg",
		ReAuthConfirmed: true,
	}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("ожидалась ошибка ErrInvalidRequest при пустом meaning, получено: %v", err)
	}

	// Отказ при просроченном auth_time (> 120 с).
	opStale := opFresh
	opStale.AuthTime = time.Now().UTC().Add(-5 * time.Minute)
	if _, err := svc.Sign(ctx, opStale, SignRequest{
		EntityType:      "weigh_step",
		EntityID:        "WD-01",
		Meaning:         MeaningPerformedBy,
		Reason:          "Фиксация веса",
		Payload:         "net=10.500kg",
		ReAuthConfirmed: true,
	}); !errors.Is(err, ErrReAuthRequired) {
		t.Fatalf("ожидалась ошибка ErrReAuthRequired при просроченном auth_time, получено: %v", err)
	}

	// Успешное подписание с подтверждением через DirectoryAuthenticator.
	sig, err := svc.Sign(ctx, opStale, SignRequest{
		EntityType:  "weigh_step",
		EntityID:    "WD-01",
		Meaning:     MeaningPerformedBy,
		Reason:      "Завершение навески АФС",
		Payload:     "net=10.500kg",
		ReAuthProof: "REAUTH:ivanov.op",
	})
	if err != nil {
		t.Fatalf("ожидалась успешная подпись: %v", err)
	}
	if sig.ID == "" || sig.Signature == "" || sig.AuditRecordID == 0 {
		t.Fatalf("незаполненные реквизиты подписи: %+v", sig)
	}

	// Проверка целостности audit_trail после отказов и успешной подписи.
	rep, err := auditSvc.VerifyChain(ctx)
	if err != nil || !rep.Valid || rep.CheckedRecords != 3 {
		t.Fatalf("ожидались 3 валидные записи аудита, получено: %+v err=%v", rep, err)
	}
}

// TestOQ04_FourEyesRuleAndAuditLogging проверяет жёсткий отказ при нарушении правила «четыре глаза»
// и обязательную фиксацию отказа в неизменяемом audit_trail.
func TestOQ04_FourEyesRuleAndAuditLogging(t *testing.T) {
	svc, auditSvc, _ := setupESignTest(t)
	ctx := context.Background()

	op := auth.Principal{
		ID:       "10000000-0000-4000-8000-000000000001",
		Login:    "ivanov.op",
		FullName: "Иванов Алексей Петрович",
		Roles:    []auth.Role{auth.RoleOperator},
		AuthTime: time.Now().UTC(),
	}
	otherOp := auth.Principal{
		ID:       "10000000-0000-4000-8000-000000000011",
		Login:    "petrov.op",
		FullName: "Петров Виктор Иванович",
		Roles:    []auth.Role{auth.RoleOperator},
		AuthTime: time.Now().UTC(),
	}
	supervisor := auth.Principal{
		ID:       "10000000-0000-4000-8000-000000000002",
		Login:    "smirnova.sup",
		FullName: "Смирнова Елена Викторовна",
		Roles:    []auth.Role{auth.RoleSupervisor},
		AuthTime: time.Now().UTC(),
	}

	first, err := svc.Sign(ctx, op, SignRequest{
		EntityType:      "weigh_step",
		EntityID:        "WD-42",
		Meaning:         MeaningPerformedBy,
		Reason:          "Выполнено дозирование компонента",
		Payload:         "batch=B2026-01;lot=L-99;net=25.000kg",
		ReAuthConfirmed: true,
	})
	if err != nil {
		t.Fatalf("ошибка первой подписи: %v", err)
	}

	// Попытка самоподписания должна быть отклонена.
	if _, err := svc.Cosign(ctx, op, CosignRequest{
		ParentSignatureID: first.ID,
		Meaning:           MeaningVerifiedBy,
		Reason:            "Попытка самоконтроля",
		ReAuthConfirmed:   true,
	}); !errors.Is(err, ErrFourEyesViolation) {
		t.Fatalf("ожидалась ошибка ErrFourEyesViolation, получено: %v", err)
	}

	// Попытка второго подписания другим оператором без роли supervisor/qa должна быть отклонена.
	if _, err := svc.Cosign(ctx, otherOp, CosignRequest{
		ParentSignatureID: first.ID,
		Meaning:           MeaningVerifiedBy,
		Reason:            "Проверка оператором",
		ReAuthConfirmed:   true,
	}); !errors.Is(err, ErrInsufficientCosignRole) {
		t.Fatalf("ожидалась ошибка ErrInsufficientCosignRole, получено: %v", err)
	}

	// Успешное второе подписание контролёром (supervisor).
	second, err := svc.Cosign(ctx, supervisor, CosignRequest{
		ParentSignatureID: first.ID,
		Meaning:           MeaningVerifiedBy,
		Reason:            "Вес и тарная этикетка проверены",
		ReAuthConfirmed:   true,
	})
	if err != nil {
		t.Fatalf("ожидалось успешное второе подписание: %v", err)
	}
	if second.ParentSignatureID != first.ID || second.PayloadHash != first.PayloadHash {
		t.Fatalf("некорректная связь второй подписи с первичной: %+v", second)
	}

	// Проверка, что отказы зафиксированы в audit_trail.
	rejected, total, err := auditSvc.List(ctx, audit.Filter{Action: "ESIGN_COSIGN_REJECTED"})
	if err != nil || total != 2 || len(rejected) != 2 {
		t.Fatalf("ожидались 2 записи ESIGN_COSIGN_REJECTED в audit_trail, получено total=%d err=%v", total, err)
	}
}
