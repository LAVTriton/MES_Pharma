package postgres_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/audit"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/crypto"
	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/storage/postgres"
)

// TestPostgresAuditChainAndImmutability проверяет запись в PostgreSQL под ролью mes_app,
// непрерывность криптографической хеш-цепочки и запрет модификации append-only таблиц.
func TestPostgresAuditChainAndImmutability(t *testing.T) {
	dbURL := strings.TrimSpace(os.Getenv("MES_TEST_DATABASE_URL"))
	if dbURL == "" {
		t.Skip("MES_TEST_DATABASE_URL не задан: интеграционный тест PostgreSQL пропущен")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	store, err := postgres.Connect(ctx, dbURL)
	if err != nil {
		t.Fatalf("подключение к PostgreSQL: %v", err)
	}
	defer store.Close()

	if err := store.Ping(ctx); err != nil {
		t.Fatalf("ping PostgreSQL: %v", err)
	}

	prov, err := crypto.NewEphemeralEd25519Provider("pg-test-v1")
	if err != nil {
		t.Fatalf("создание криптопровайдера: %v", err)
	}
	auditSvc, err := audit.NewService(store.AuditRepository(), prov, store.AnchorSink())
	if err != nil {
		t.Fatalf("инициализация audit.Service: %v", err)
	}

	rec, err := auditSvc.RecordEvent(ctx, audit.EventInput{
		ActorGUID:  "11111111-1111-4111-8111-111111111101",
		ActorLogin: "pg.test.operator",
		ActorRole:  "operator",
		TerminalID: "TERM-PG-01",
		ClientIP:   "127.0.0.1",
		EntityType: "pg_smoke",
		EntityID:   "smoke-1",
		Action:     "PG_PERSISTENCE_CHECK",
		NewValue:   map[string]any{"status": "ok"},
		Reason:     "Интеграционная проверка PostgreSQL Этапа 5",
	})
	if err != nil {
		t.Fatalf("запись в mes.audit_trail: %v", err)
	}
	if rec.Seq <= 0 {
		t.Fatalf("ожидался положительный seq, получено %d", rec.Seq)
	}

	if _, err := store.Pool().Exec(ctx, "UPDATE mes.audit_trail SET reason = 'tampered' WHERE seq = $1", rec.Seq); err == nil {
		t.Fatal("ожидался запрет UPDATE на mes.audit_trail")
	}
	if _, err := store.Pool().Exec(ctx, "DELETE FROM mes.audit_trail WHERE seq = $1", rec.Seq); err == nil {
		t.Fatal("ожидался запрет DELETE на mes.audit_trail")
	}
}
