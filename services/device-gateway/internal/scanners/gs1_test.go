package scanners

import (
	"errors"
	"testing"
)

func TestParseDataMatrixWithFNC1(t *testing.T) {
	raw := "]d2" + "0104607012345677" + "21ABC123" + GS + "17271231" + "10LOT-42"
	els, err := Parse(raw)
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	want := map[string]string{"01": "04607012345677", "21": "ABC123", "17": "271231", "10": "LOT-42"}
	if len(els) != len(want) {
		t.Fatalf("ожидалось %d элементов, получено %d", len(want), len(els))
	}
	for _, e := range els {
		if want[e.AI] != e.Value {
			t.Errorf("AI %s: ожидалось %q, получено %q", e.AI, want[e.AI], e.Value)
		}
	}
}

func TestParseGS1128SSCC(t *testing.T) {
	els, err := Parse("]C1" + "00" + "346070123456789010")
	if err != nil {
		t.Fatalf("неожиданная ошибка: %v", err)
	}
	if len(els) != 1 || els[0].AI != "00" || els[0].Value != "346070123456789010" {
		t.Fatalf("некорректный SSCC: %+v", els)
	}
}

func TestInvalidCheckDigitRejected(t *testing.T) {
	_, err := Parse("0104607012345678")
	if !errors.Is(err, ErrInvalidCheckDigit) {
		t.Fatalf("ожидалась ошибка контрольной цифры, получено: %v", err)
	}
}

func TestInvalidDateRejected(t *testing.T) {
	if _, err := Parse("0104607012345677" + "17271345"); err == nil {
		t.Fatal("ожидалась ошибка недопустимой даты")
	}
}

func TestUnknownAIRejected(t *testing.T) {
	if _, err := Parse("99XYZ"); err == nil {
		t.Fatal("ожидалась ошибка неизвестного AI")
	}
}

func TestValidateCheckDigit(t *testing.T) {
	cases := map[string]bool{"04607012345677": true, "04607012345678": false, "96385074": true}
	for code, ok := range cases {
		if err := ValidateCheckDigit(code); (err == nil) != ok {
			t.Errorf("%s: ожидалась корректность=%v, ошибка=%v", code, ok, err)
		}
	}
}
