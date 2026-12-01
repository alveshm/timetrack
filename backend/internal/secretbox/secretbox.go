// Package secretbox cifra segredos que precisam ficar no banco, como os tokens
// OAuth das integrações (M05).
//
// Usa AES-256-GCM. Cada valor cifrado leva um byte de versão, o id da chave
// (4 bytes do SHA-256 dela) e o nonce, então dá para trocar a chave sem perder
// os dados antigos: a chave nova cifra, e as antigas continuam abrindo o que
// cifraram até o próximo refresh regravar com a nova.
//
// O "associated data" (aad) amarra o valor ao dono: um token copiado para a
// linha de outra pessoa não abre.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

const (
	version   = 1
	keySize   = 32
	keyIDSize = 4
)

// ErrDecrypt indica um valor que não abre com nenhuma das chaves conhecidas.
var ErrDecrypt = errors.New("secretbox: não foi possível decifrar (chave errada ou valor adulterado)")

type key struct {
	id   [keyIDSize]byte
	aead cipher.AEAD
}

// Box cifra com a primeira chave e decifra com qualquer uma.
type Box struct {
	keys []key
}

// New cria um Box. A primeira chave cifra; as outras só decifram (rotação).
// Cada chave tem 32 bytes.
func New(keys ...[]byte) (*Box, error) {
	if len(keys) == 0 {
		return nil, errors.New("secretbox: nenhuma chave")
	}
	b := &Box{}
	for i, k := range keys {
		if len(k) != keySize {
			return nil, fmt.Errorf("secretbox: a chave %d tem %d bytes, precisa de %d", i+1, len(k), keySize)
		}
		block, err := aes.NewCipher(k)
		if err != nil {
			return nil, err
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(k)
		var id [keyIDSize]byte
		copy(id[:], sum[:keyIDSize])
		b.keys = append(b.keys, key{id: id, aead: aead})
	}
	return b, nil
}

// ParseKey lê uma chave em base64 (padrão ou URL, com ou sem "="), como sai de
// `openssl rand -base64 32`.
func ParseKey(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if k, err := enc.DecodeString(s); err == nil {
			if len(k) != keySize {
				return nil, fmt.Errorf("a chave tem %d bytes, precisa de %d (gere com: openssl rand -base64 32)", len(k), keySize)
			}
			return k, nil
		}
	}
	return nil, errors.New("a chave não é base64 válido (gere com: openssl rand -base64 32)")
}

// Seal cifra plaintext. aad precisa ser o mesmo no Open.
func (b *Box) Seal(plaintext, aad []byte) ([]byte, error) {
	k := b.keys[0]
	nonce := make([]byte, k.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out := make([]byte, 0, 1+keyIDSize+len(nonce)+len(plaintext)+k.aead.Overhead())
	out = append(out, version)
	out = append(out, k.id[:]...)
	out = append(out, nonce...)
	return k.aead.Seal(out, nonce, plaintext, aad), nil
}

// Open decifra um valor de Seal.
func (b *Box) Open(sealed, aad []byte) ([]byte, error) {
	if len(sealed) < 1+keyIDSize || sealed[0] != version {
		return nil, ErrDecrypt
	}
	id := sealed[1 : 1+keyIDSize]
	for _, k := range b.keys {
		if string(k.id[:]) != string(id) {
			continue
		}
		rest := sealed[1+keyIDSize:]
		ns := k.aead.NonceSize()
		if len(rest) < ns {
			return nil, ErrDecrypt
		}
		pt, err := k.aead.Open(nil, rest[:ns], rest[ns:], aad)
		if err != nil {
			return nil, ErrDecrypt
		}
		return pt, nil
	}
	return nil, ErrDecrypt
}
