package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Parâmetros do argon2id: a primeira opção recomendada pela OWASP
// (19 MiB de memória, 2 passadas, 1 thread). Ficam gravados em cada hash,
// então subir os números depois não invalida as senhas já salvas.
var argonParams = struct {
	memory  uint32 // KiB
	time    uint32
	threads uint8
	keyLen  uint32
	saltLen int
}{memory: 19 * 1024, time: 2, threads: 1, keyLen: 32, saltLen: 16}

// Limites da senha. O máximo evita gastar CPU com textos enormes.
const (
	MinPasswordLength = 8
	maxPasswordBytes  = 256
)

// ErrWeakPassword é a senha fora das regras.
var ErrWeakPassword = errors.New("senha fraca")

// checkPassword aplica as regras de senha: de 8 caracteres a 256 bytes e
// diferente do e-mail.
func checkPassword(password, email string) error {
	if utf8.RuneCountInString(password) < MinPasswordLength || len(password) > maxPasswordBytes {
		return ErrWeakPassword
	}
	if strings.EqualFold(strings.TrimSpace(password), email) {
		return ErrWeakPassword
	}
	return nil
}

// hashPassword devolve o hash argon2id no formato PHC:
// $argon2id$v=19$m=19456,t=2,p=1$<sal>$<hash>.
func hashPassword(password string) (string, error) {
	salt := make([]byte, argonParams.saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	p := argonParams
	key := argon2.IDKey([]byte(password), salt, p.time, p.memory, p.threads, p.keyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.memory, p.time, p.threads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// verifyPassword confere a senha com um hash de hashPassword, em tempo constante.
func verifyPassword(password, encoded string) (bool, error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errors.New("hash de senha em formato desconhecido")
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false, errors.New("versão do argon2 desconhecida")
	}
	var memory, time uint32
	var threads uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &time, &threads); err != nil {
		return false, fmt.Errorf("parâmetros do argon2: %w", err)
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return false, err
	}
	want, err := b64.DecodeString(parts[5])
	if err != nil {
		return false, err
	}
	got := argon2.IDKey([]byte(password), salt, time, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1, nil
}

// dummyHash é conferido quando o e-mail não existe, para o login levar o mesmo
// tempo e não revelar quem tem conta.
var dummyHash = func() string {
	h, err := hashPassword(randomToken())
	if err != nil {
		panic(err)
	}
	return h
}()
