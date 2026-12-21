package audit

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/LAVTriton/MES_Pharma/services/mes-core/internal/crypto"
)

// TestOQ01_AuditChainIntegrityAndSequentiality проверяет требования GAMP 5 OQ-01:
// формирование непрерывной хеш-цепочки SHA-256 и криптоподписи каждой записи журнала аудита.
func TestOQ01_AuditChainIntegrityAndSequentiality(t *testing.T) {
	provider, err := crypto.NewEphemeralEd25519Provider("v1")
	if err != nil {
		t.Fatal(err)
	}
	repo := NewMemoryRepository()
	svc, err := NewService(repo, provider, NoopAnchorSink{})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	r1, err := svc.RecordEvent(ctx, EventInput{
		ActorGUID:  "guid-op-01",
		ActorLogin: "ivanov.op",
		ActorRole:  "operator",
		EntityType: "equipment",
		EntityID:   "SC-01",
		Action:     "STATUS_CHANGED",
		OldValue:   map[string]string{"status": "DIRTY"},
		NewValue:   map[string]string{"status": "CLEAN"},
		Reason:     "Плановая очистка весового поста",
	})
	if err != nil {
		t.Fatalf("ошибка записи r1: %v", err)
	}
	if r1.Seq != 1 || r1.PrevHash != GenesisHash || len(r1.RecordHash) != 64 || r1.Signature == "" {
		t.Fatalf("некорректная первая запись цепочки: %+v", r1)
	}

	r2, err := svc.RecordEvent(ctx, EventInput{
		ActorGUID:  "guid-qa-01",
		ActorLogin: "kuznetsov.qa",
		ActorRole:  "qa",
		EntityType: "batch",
		EntityID:   "B-2026-001",
		Action:     "BATCH_RELEASED",
		Reason:     "Подтверждение соответствия спецификации",
	})
	if err != nil {
		t.Fatalf("ошибка записи r2: %v", err)
	}
	if r2.Seq != 2 || r2.PrevHash != r1.RecordHash {
		t.Fatalf("нарушена связность цепочки: seq=%d prev=%s expected=%s", r2.Seq, r2.PrevHash, r1.RecordHash)
	}

	report, err := svc.VerifyChain(ctx)
	if err != nil {
		t.Fatalf("ошибка проверки цепочки: %v", err)
	}
	if !report.Valid || report.CheckedRecords != 2 || report.HeadHash != r2.RecordHash {
		t.Fatalf("ожидалась валидная цепочка из 2 записей, получено: %+v", report)
	}
}

// TestOQ02_AuditChainTamperDetection проверяет требования GAMP 5 OQ-02:
// выявление любой подмены данных, хеша, подписи или последовательности с точным указанием seq.
func TestOQ02_AuditChainTamperDetection(t *testing.T) {
	ctx := context.Background()

	makePopulated := func(t *testing.T) (*MemoryRepository, *Service) {
		t.Helper()
		provider, err := crypto.NewEphemeralEd25519Provider("v1")
		if err != nil {
			t.Fatal(err)
		}
		repo := NewMemoryRepository()
		svc, err := NewService(repo, provider, NoopAnchorSink{})
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 3; i++ {
			if _, err := svc.RecordEvent(ctx, EventInput{
				ActorGUID:  "guid-op-01",
				ActorLogin: "ivanov.op",
				ActorRole:  "operator",
				EntityType: "weigh_step",
				EntityID:   "WD-01",
				Action:     "WEIGHT_RECORDED",
				NewValue:   map[string]int{"step": i + 1},
				Reason:     "Фиксация стабильного веса",
			}); err != nil {
				t.Fatal(err)
			}
		}
		return repo, svc
	}

	t.Run("подмена_поля_данных", func(t *testing.T) {
		repo, svc := makePopulated(t)
		repo.mu.Lock()
		repo.records[1].Reason = "Несанкционированное изменение"
		repo.mu.Unlock()

		rep, err := svc.VerifyChain(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Valid || rep.FirstCorruptedSeq != 2 {
			t.Fatalf("ожидалось обнаружение подмены на seq=2, получено: %+v", rep)
		}
	})

	t.Run("подмена_криптоподписи", func(t *testing.T) {
		repo, svc := makePopulated(t)
		repo.mu.Lock()
		repo.records[2].Signature = "AAAA"
		repo.mu.Unlock()

		rep, err := svc.VerifyChain(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Valid || rep.FirstCorruptedSeq != 3 {
			t.Fatalf("ожидалось обнаружение подмены подписи на seq=3, получено: %+v", rep)
		}
	})

	t.Run("разрыв_prev_hash", func(t *testing.T) {
		repo, svc := makePopulated(t)
		repo.mu.Lock()
		repo.records[1].PrevHash = GenesisHash
		repo.mu.Unlock()

		rep, err := svc.VerifyChain(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if rep.Valid || rep.FirstCorruptedSeq != 2 {
			t.Fatalf("ожидалось обнаружение разрыва prev_hash на seq=2, получено: %+v", rep)
		}
	})
}

func TestAuditFilteringAndSyslogFormat(t *testing.T) {
	provider, err := crypto.NewEphemeralEd25519Provider("v1")
	if err != nil {
		t.Fatal(err)
	}
	repo := NewMemoryRepository()
	svc, err := NewService(repo, provider, NoopAnchorSink{})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	rec, err := svc.RecordEvent(ctx, EventInput{
		OccurredAt: time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC),
		ActorGUID:  "guid-sup-01",
		ActorLogin: "smirnova.sup",
		ActorRole:  "supervisor",
		EntityType: "esignature",
		EntityID:   "ES-100",
		Action:     "ESIGN_SIGNED",
	})
	if err != nil {
		t.Fatal(err)
	}

	items, total, err := svc.List(ctx, Filter{EntityType: "esignature", ActorID: "smirnova.sup", Action: "ESIGN_SIGNED"})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(items) != 1 || items[0].Seq != rec.Seq {
		t.Fatalf("некорректный результат фильтрации: total=%d len=%d", total, len(items))
	}

	sink := SyslogAnchorSink{Hostname: "mes-core-01", AppName: "mes-audit"}
	msg := sink.FormatRFC5424(rec)
	if !strings.HasPrefix(msg, "<134>1 ") || !strings.Contains(msg, rec.RecordHash) {
		t.Fatalf("некорректный формат RFC 5424: %s", msg)
	}
}
