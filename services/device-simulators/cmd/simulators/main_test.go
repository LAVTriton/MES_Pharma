package main

import "testing"

// Тест OQ-10: программный запрет запуска эмуляторов вне DEV/TEST.
func TestCheckEnvironment(t *testing.T) {
	for _, env := range []string{"dev", "test"} {
		if err := CheckEnvironment(env); err != nil {
			t.Errorf("%s: ожидался успешный запуск, получено %v", env, err)
		}
	}
	for _, env := range []string{"prod", "PROD", "production", ""} {
		if err := CheckEnvironment(env); err == nil {
			t.Errorf("%q: ожидался запрет запуска", env)
		}
	}
}
