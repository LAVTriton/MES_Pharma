// Пакет scanners содержит серверную валидацию штрих-кодов GS1-128 и GS1 DataMatrix.
package scanners

import (
	"errors"
	"fmt"
	"strings"
)

// GS — разделитель FNC1 (ASCII 29) для полей переменной длины.
const GS = ""

// ErrInvalidCheckDigit — неверная контрольная цифра GTIN/SSCC.
var ErrInvalidCheckDigit = errors.New("неверная контрольная цифра")

type aiSpec struct {
	fixed  int // длина данных для фиксированных AI; 0 — переменная
	maxLen int
	name   string
}

var aiTable = map[string]aiSpec{
	"00":  {fixed: 18, name: "SSCC"},
	"01":  {fixed: 14, name: "GTIN"},
	"02":  {fixed: 14, name: "CONTENT"},
	"10":  {maxLen: 20, name: "BATCH/LOT"},
	"11":  {fixed: 6, name: "PROD DATE"},
	"15":  {fixed: 6, name: "BEST BEFORE"},
	"17":  {fixed: 6, name: "USE BY / EXPIRY"},
	"21":  {maxLen: 20, name: "SERIAL"},
	"37":  {maxLen: 8, name: "COUNT"},
	"91":  {maxLen: 90, name: "COMPANY INTERNAL"},
	"92":  {maxLen: 90, name: "COMPANY INTERNAL"},
	"93":  {maxLen: 90, name: "COMPANY INTERNAL"},
	"240": {maxLen: 30, name: "ADDITIONAL ID"},
	"400": {maxLen: 30, name: "ORDER NUMBER"},
}

// Element — элемент данных GS1 (Application Identifier и значение).
type Element struct {
	AI    string
	Name  string
	Value string
}

// Parse разбирает строку GS1 (с префиксом символики ]C1, ]d2, ]Q3 или без него).
func Parse(raw string) ([]Element, error) {
	s := raw
	for _, p := range []string{"]C1", "]d2", "]Q3", "]e0"} {
		s = strings.TrimPrefix(s, p)
	}
	s = strings.TrimPrefix(s, GS)
	if s == "" {
		return nil, errors.New("пустой штрих-код")
	}
	var out []Element
	for len(s) > 0 {
		ai, spec, ok := lookupAI(s)
		if !ok {
			return nil, fmt.Errorf("неизвестный или неподдерживаемый AI в позиции: %q", truncate(s, 4))
		}
		s = s[len(ai):]
		var val string
		if spec.fixed > 0 {
			if len(s) < spec.fixed {
				return nil, fmt.Errorf("AI %s: недостаточная длина данных", ai)
			}
			val, s = s[:spec.fixed], s[spec.fixed:]
			s = strings.TrimPrefix(s, GS)
		} else {
			idx := strings.Index(s, GS)
			if idx < 0 {
				val, s = s, ""
			} else {
				val, s = s[:idx], s[idx+1:]
			}
			if len(val) == 0 || len(val) > spec.maxLen {
				return nil, fmt.Errorf("AI %s: недопустимая длина значения %d", ai, len(val))
			}
		}
		if ai == "01" || ai == "02" || ai == "00" {
			if err := ValidateCheckDigit(val); err != nil {
				return nil, fmt.Errorf("AI %s: %w", ai, err)
			}
		}
		if ai == "11" || ai == "15" || ai == "17" {
			if err := validateYYMMDD(val); err != nil {
				return nil, fmt.Errorf("AI %s: %w", ai, err)
			}
		}
		out = append(out, Element{AI: ai, Name: spec.name, Value: val})
	}
	return out, nil
}

func lookupAI(s string) (string, aiSpec, bool) {
	for _, n := range []int{2, 3, 4} {
		if len(s) >= n {
			if spec, ok := aiTable[s[:n]]; ok {
				return s[:n], spec, true
			}
		}
	}
	return "", aiSpec{}, false
}

// ValidateCheckDigit проверяет контрольную цифру GS1 (алгоритм mod 10).
func ValidateCheckDigit(code string) error {
	if len(code) < 2 {
		return ErrInvalidCheckDigit
	}
	sum := 0
	for i := len(code) - 2; i >= 0; i-- {
		c := code[i]
		if c < '0' || c > '9' {
			return fmt.Errorf("недопустимый символ %q", c)
		}
		d := int(c - '0')
		if (len(code)-2-i)%2 == 0 {
			d *= 3
		}
		sum += d
	}
	check := (10 - sum%10) % 10
	if int(code[len(code)-1]-'0') != check {
		return ErrInvalidCheckDigit
	}
	return nil
}

func validateYYMMDD(v string) error {
	for _, c := range v {
		if c < '0' || c > '9' {
			return errors.New("дата должна содержать только цифры")
		}
	}
	mm := (v[2]-'0')*10 + (v[3] - '0')
	dd := (v[4]-'0')*10 + (v[5] - '0')
	if mm < 1 || mm > 12 || dd > 31 {
		return errors.New("недопустимая дата YYMMDD")
	}
	return nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
