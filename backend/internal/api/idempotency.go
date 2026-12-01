package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
)

// idempotent roda run numa transação e grava o resultado (em JSON) em out.
//
// Com key, a resposta fica guardada por 24 h em idempotency_keys: repetir a
// mesma operação com a mesma chave e o mesmo pedido devolve a resposta
// guardada sem rodar run de novo; com outro pedido, 422. Duas requisições com a
// mesma chave ao mesmo tempo esperam uma pela outra (trava consultiva), então
// só uma cria. Só sucesso fica guardado: se run falha, nada muda no banco e o
// cliente pode repetir.
func (t *timeEntries) idempotent(ctx context.Context, p auth.Principal, key *string, op string, req any, out any, run func(q *db.Queries) (any, error)) error {
	tx, err := t.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := db.New(tx)

	var hash []byte
	if key != nil {
		if *key == "" || len(*key) > 255 {
			return invalid("Idempotency-Key precisa ter de 1 a 255 caracteres")
		}
		body, err := json.Marshal(req)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(body)
		hash = sum[:]

		if err := q.LockIdempotencyKey(ctx, p.UserID.String()+":"+*key); err != nil {
			return err
		}
		prev, err := q.GetIdempotencyKey(ctx, db.GetIdempotencyKeyParams{UserID: p.UserID, Key: *key})
		switch {
		case err == nil:
			if prev.Operation != op || !bytes.Equal(prev.RequestHash, hash) {
				return errIdempotencyReused
			}
			return json.Unmarshal(prev.Response, out)
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
	}

	res, err := run(q)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(res)
	if err != nil {
		return err
	}
	if key != nil {
		err := q.SaveIdempotencyKey(ctx, db.SaveIdempotencyKeyParams{
			UserID:      p.UserID,
			Key:         *key,
			Operation:   op,
			RequestHash: hash,
			StatusCode:  http.StatusCreated,
			Response:    raw,
		})
		if err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}
