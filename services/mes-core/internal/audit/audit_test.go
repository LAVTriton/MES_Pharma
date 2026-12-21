package audit

import (
	"testing"
	"time"
)

func TestComputeHashChangesWithPrevHash(t *testing.T) {
	r := AuditRecord{OccurredAt: time.Unix(0, 0), ActorGUID: "u1", Action: "CREATE", EntityType: "equipment", EntityID: "SC-01"}
	h1, err := r.ComputeHash()
	if err != nil {
		t.Fatal(err)
	}
	r.PrevHash = h1
	h2, _ := r.ComputeHash()
	if h1 == h2 || len(h1) != 64 {
		t.Fatalf("хеш-цепочка сформирована некорректно: %s / %s", h1, h2)
	}
}
