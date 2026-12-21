// Пакет reports — промежуточный отчёт по стадии по принципу Review by Exception (PDF/A).
package reports

import "context"

// Exception — исключение, выносимое на первый лист отчёта.
type Exception struct {
	Kind        string // OUT_OF_TOLERANCE, MANUAL_ENTRY, REPRINT, EMS_ALARM
	Description string
	AuditRef    int64
}

// StageReport — сводный отчёт стадии.
type StageReport struct {
	BatchID    string
	Stage      string
	Exceptions []Exception
}

// Generator формирует отчёт стадии в формате PDF/A.
type Generator interface {
	Generate(ctx context.Context, batchID, stage string) (StageReport, []byte, error)
}
