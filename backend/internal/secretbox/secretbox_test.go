package secretbox

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"testing"
)

func newKey(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, keySize)
	if _, err := rand.Read(k); err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpen(t *testing.T) {
	b, err := New(newKey(t))
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := b.Seal([]byte("token"), []byte("user-1"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte("token")) {
		t.Fatal("valor cifrado contém o texto puro")
	}
	got, err := b.Open(sealed, []byte("user-1"))
	if err != nil || string(got) != "token" {
		t.Fatalf("Open = %q, %v", got, err)
	}

	// Outro dono não abre.
	if _, err := b.Open(sealed, []byte("user-2")); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("Open com outro aad = %v, quer ErrDecrypt", err)
	}
	// Adulterado não abre.
	sealed[len(sealed)-1] ^= 1
	if _, err := b.Open(sealed, []byte("user-1")); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("Open adulterado = %v, quer ErrDecrypt", err)
	}
	if _, err := b.Open(nil, nil); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("Open vazio = %v, quer ErrDecrypt", err)
	}
}

func TestRotation(t *testing.T) {
	oldKey, newK := newKey(t), newKey(t)
	oldBox, _ := New(oldKey)
	sealed, _ := oldBox.Seal([]byte("antigo"), nil)

	rotated, err := New(newK, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := rotated.Open(sealed, nil); err != nil || string(got) != "antigo" {
		t.Fatalf("Open com chave antiga = %q, %v", got, err)
	}
	fresh, _ := rotated.Seal([]byte("novo"), nil)
	if _, err := oldBox.Open(fresh, nil); !errors.Is(err, ErrDecrypt) {
		t.Fatal("valor novo deveria usar a chave nova")
	}
}

func TestParseKey(t *testing.T) {
	k := newKey(t)
	for _, s := range []string{
		base64.StdEncoding.EncodeToString(k),
		base64.RawURLEncoding.EncodeToString(k),
		" " + base64.StdEncoding.EncodeToString(k) + "\n",
	} {
		got, err := ParseKey(s)
		if err != nil || !bytes.Equal(got, k) {
			t.Fatalf("ParseKey(%q) = %v", s, err)
		}
	}
	if _, err := ParseKey(base64.StdEncoding.EncodeToString(k[:16])); err == nil {
		t.Fatal("chave curta deveria falhar")
	}
	if _, err := ParseKey("não é base64!"); err == nil {
		t.Fatal("texto inválido deveria falhar")
	}
	if _, err := New(k[:10]); err == nil {
		t.Fatal("New com chave curta deveria falhar")
	}
}
