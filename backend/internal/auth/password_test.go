package auth

import (
	"errors"
	"strings"
	"testing"
)

func TestHashAndVerifyPassword(t *testing.T) {
	h, err := hashPassword("correta cavalo bateria")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("formato inesperado: %s", h)
	}
	h2, _ := hashPassword("correta cavalo bateria")
	if h == h2 {
		t.Fatal("dois hashes da mesma senha deviam ter sais diferentes")
	}
	if ok, err := verifyPassword("correta cavalo bateria", h); err != nil || !ok {
		t.Fatalf("senha certa recusada: %v %v", ok, err)
	}
	if ok, _ := verifyPassword("Correta cavalo bateria", h); ok {
		t.Fatal("senha errada aceita")
	}
	if _, err := verifyPassword("x", "$2a$10$bcrypt"); err == nil {
		t.Fatal("formato desconhecido devia dar erro")
	}
}

func TestCheckPassword(t *testing.T) {
	cases := map[string]bool{
		"1234567":                 false,
		"12345678":                true,
		"çãoçãoçã":                true, // 8 caracteres, mais bytes
		"ana@empresa.com":         false,
		strings.Repeat("a", 257):  false,
		"uma frase longa e boa!!": true,
	}
	for pw, ok := range cases {
		err := checkPassword(pw, "ana@empresa.com")
		if ok != (err == nil) || (err != nil && !errors.Is(err, ErrWeakPassword)) {
			t.Errorf("checkPassword(%q) = %v", pw, err)
		}
	}
}
