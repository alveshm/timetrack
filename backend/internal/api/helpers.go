package api

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	_ "time/tzdata" // fusos IANA dentro do binário, para validar sem depender da imagem
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
)

// errNoStore aparece quando o Server foi criado sem banco com transações.
var errNoStore = errors.New("api: Server sem Store (passe o pool do banco em NewServer)")

func apiError(code, msg string) Error { return Error{Code: code, Message: msg} }

var (
	errUnauthenticated = apiError("unauthenticated", "faça login para continuar")
	errForbiddenAdmin  = apiError("forbidden", "só um admin pode fazer isso")
)

// principal devolve a pessoa da sessão. As rotas protegidas sempre têm uma
// (o middleware respondeu 401 antes); ok false só acontece fora do roteador.
func principal(ctx context.Context) (auth.Principal, bool) { return auth.FromContext(ctx) }

// queries devolve as queries sobre o pool.
func (s *Server) queries() (*db.Queries, error) {
	if s.store == nil {
		return nil, errNoStore
	}
	return db.New(s.store), nil
}

// inTx roda fn numa transação: a mudança e o registro de auditoria entram
// juntos ou não entram.
func (s *Server) inTx(ctx context.Context, fn func(q *db.Queries) error) error {
	if s.store == nil {
		return errNoStore
	}
	return pgx.BeginFunc(ctx, s.store, func(tx pgx.Tx) error { return fn(db.New(tx)) })
}

// audit grava uma ação de admin em audit_log.
func audit(ctx context.Context, q *db.Queries, p auth.Principal, entity string, id uuid.UUID, action string, diff any) error {
	b, err := json.Marshal(diff)
	if err != nil {
		return err
	}
	actor := p.UserID
	return q.InsertAuditLog(ctx, db.InsertAuditLogParams{
		OrganizationID: p.OrganizationID,
		ActorID:        &actor,
		Entity:         entity,
		EntityID:       id,
		Action:         action,
		Diff:           b,
	})
}

// isUniqueViolation diz se err é uma chave única repetida (nome de equipe ou
// atividade, e-mail de pessoa).
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func isNotFound(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// cleanName tira espaços das pontas e confere o tamanho em caracteres.
func cleanName(s string, max int) (string, bool) {
	s = strings.TrimSpace(s)
	n := utf8.RuneCountInString(s)
	return s, n >= 1 && n <= max
}

// validTimezone aceita só fusos IANA ("America/Sao_Paulo"), não "Local".
func validTimezone(tz string) bool {
	if tz == "" || tz == "Local" {
		return false
	}
	_, err := time.LoadLocation(tz)
	return err == nil
}

func validRole(r Role) bool {
	return r == Member || r == Manager || r == Admin
}

// errMemberNotFound desfaz a transação quando a equipe ou a pessoa não é da
// organização (ou a pessoa não está na equipe).
var errMemberNotFound = errors.New("membro não encontrado")
