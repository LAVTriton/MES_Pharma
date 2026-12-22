package main

import (
	"errors"
	"testing"
)

func TestValidateGatewayEnv_ForbidsDatabaseURL(t *testing.T) {
	t.Setenv("MES_DATABASE_URL", "")
	if err := validateGatewayEnv(); err != nil {
		t.Fatalf("ожидалась успешная проверка без MES_DATABASE_URL, получено: %v", err)
	}

	t.Setenv("MES_DATABASE_URL", "postgres://mes_app@127.0.0.1:5432/mes")
	err := validateGatewayEnv()
	if !errors.Is(err, ErrDatabaseAccessForbidden) {
		t.Fatalf("ожидалась ошибка ErrDatabaseAccessForbidden при заданном MES_DATABASE_URL, получено: %v", err)
	}
}
