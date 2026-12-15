package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
)

// Limites dos lançamentos.
const (
	// MaxEntryDuration é o maior bloco aceito. Mais que isso é quase sempre
	// erro de digitação (fim no dia seguinte).
	MaxEntryDuration = 24 * time.Hour
	// MaxListRange é o maior intervalo de GET /time-entries.
	MaxListRange = 62 * 24 * time.Hour
	// MaxBulkItems é o maior lote de POST /time-entries/bulk.
	MaxBulkItems = 200
	// MaxDescriptionLength é o maior texto de descrição, em caracteres.
	MaxDescriptionLength = 2000
)

// DB é o que os lançamentos precisam do banco: queries e transações.
// *pgxpool.Pool satisfaz.
type DB interface {
	db.DBTX
	Begin(ctx context.Context) (pgx.Tx, error)
}

// IssueResolver acha o id de uma issue do Jira pela chave (PROJ-123) para a
// organização da pessoa. Devolve ErrIssueNotFound quando a issue não existe.
//
// q é a transação do lançamento: use-a para ler ou gravar jira_issues (pegar
// outra conexão do pool enquanto a transação espera pode travar a API).
//
// O padrão só olha a cópia local (jira_issues). O seletor de issues (M08) pode
// trocar por um que busca no Jira com a conta da pessoa e grava a cópia.
type IssueResolver interface {
	ResolveIssue(ctx context.Context, q *db.Queries, p auth.Principal, key string) (jiraIssueID string, err error)
}

// ErrIssueNotFound é o erro de IssueResolver para uma chave desconhecida.
var ErrIssueNotFound = errors.New("issue do Jira não encontrada")

// CachedIssues é o IssueResolver padrão: só a cópia local do Jira.
type CachedIssues struct{}

// ResolveIssue procura a chave em jira_issues.
func (CachedIssues) ResolveIssue(ctx context.Context, q *db.Queries, p auth.Principal, key string) (string, error) {
	i, err := q.GetJiraIssueByKey(ctx, db.GetJiraIssueByKeyParams{OrganizationID: p.OrganizationID, Key: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrIssueNotFound
	}
	if err != nil {
		return "", err
	}
	return i.JiraIssueID, nil
}

// timeEntries guarda as dependências das rotas /time-entries.
type timeEntries struct {
	db     DB
	issues IssueResolver
	now    func() time.Time
}

// WithTimeEntries liga as rotas /time-entries. Com issues nil, as chaves de
// issue são procuradas só na cópia local do Jira.
func WithTimeEntries(pool DB, issues IssueResolver) Option {
	return func(s *Server) {
		if issues == nil {
			issues = CachedIssues{}
		}
		s.entries = &timeEntries{db: pool, issues: issues, now: time.Now}
	}
}

// entryError é um erro que vira resposta 4xx com código e mensagem.
type entryError struct {
	status int
	code   string
	msg    string
	// index é o item do lote que falhou (só em /time-entries/bulk).
	index *int
}

func (e *entryError) Error() string { return e.code + ": " + e.msg }

func newEntryError(status int, code, format string, args ...any) *entryError {
	return &entryError{status: status, code: code, msg: fmt.Sprintf(format, args...)}
}

func invalid(format string, args ...any) *entryError {
	return newEntryError(http.StatusBadRequest, "invalid_request", format, args...)
}

var (
	errUnauthenticated = newEntryError(http.StatusUnauthorized, "unauthenticated", "faça login para continuar")
	errNotFound        = newEntryError(http.StatusNotFound, "not_found", "lançamento não encontrado")
	errOverlap         = newEntryError(http.StatusConflict, "overlap",
		"o bloco se sobrepõe a outro lançamento seu (ou começa depois de um timer rodando)")
	errLocked = newEntryError(http.StatusConflict, "locked",
		"o lançamento já foi aprovado e não pode mudar")
	// A semana foi enviada ou aprovada (M15): a trava vem do gatilho do banco.
	errWeekLocked = newEntryError(http.StatusConflict, "locked",
		"a semana deste lançamento foi enviada para aprovação ou aprovada; cancele o envio ou peça para devolver")
	errPeriodClosed = newEntryError(http.StatusConflict, "period_closed",
		"o período deste lançamento foi fechado pelo admin")
	errTimerRunning = newEntryError(http.StatusConflict, "timer_running",
		"o timer deste bloco está rodando; pare o timer em vez de editar o fim")
	errVersionMismatch = newEntryError(http.StatusPreconditionFailed, "version_mismatch",
		"o lançamento mudou desde a sua última leitura; recarregue e tente de novo")
	errIfMatchRequired = newEntryError(http.StatusPreconditionRequired, "if_match_required",
		"mande If-Match com o ETag do lançamento")
	errIdempotencyReused = newEntryError(http.StatusUnprocessableEntity, "idempotency_key_reused",
		"esta Idempotency-Key já foi usada com outro pedido")
)

// issueKeyPattern é o formato de chave do Jira Cloud: projeto, hífen, número.
var issueKeyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*-[1-9][0-9]*$`)

func principal(ctx context.Context) (auth.Principal, error) {
	p, ok := auth.FromContext(ctx)
	if !ok {
		return auth.Principal{}, errUnauthenticated
	}
	return p, nil
}

// ---------- Handlers ----------

// ListTimeEntries devolve os lançamentos da pessoa logada no intervalo.
func (s *Server) ListTimeEntries(ctx context.Context, req ListTimeEntriesRequestObject) (ListTimeEntriesResponseObject, error) {
	out, err := s.listTimeEntries(ctx, req.Params)
	if err != nil {
		var e *entryError
		if !errors.As(err, &e) {
			return nil, err
		}
		body := Error{Code: e.code, Message: e.msg}
		switch e.status {
		case http.StatusBadRequest:
			return ListTimeEntries400JSONResponse{BadRequestJSONResponse(body)}, nil
		case http.StatusUnauthorized:
			return ListTimeEntries401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		}
		return nil, err
	}
	return ListTimeEntries200JSONResponse(out), nil
}

func (s *Server) listTimeEntries(ctx context.Context, params ListTimeEntriesParams) (TimeEntryList, error) {
	p, err := principal(ctx)
	if err != nil {
		return TimeEntryList{}, err
	}
	if !params.From.Before(params.To) {
		return TimeEntryList{}, invalid("from precisa ser antes de to")
	}
	if params.To.Sub(params.From) > MaxListRange {
		return TimeEntryList{}, invalid("o intervalo vai até %d dias", int(MaxListRange.Hours()/24))
	}
	rows, err := db.New(s.entries.db).ListTimeEntryViewsInRange(ctx, db.ListTimeEntryViewsInRangeParams{
		UserID:     p.UserID,
		RangeStart: params.From,
		RangeEnd:   params.To,
	})
	if err != nil {
		return TimeEntryList{}, err
	}
	items := make([]TimeEntry, 0, len(rows))
	for _, r := range rows {
		items = append(items, toTimeEntry(db.GetTimeEntryViewRow(r)))
	}
	return TimeEntryList{Items: items}, nil
}

// GetTimeEntry devolve um lançamento da pessoa logada, com o ETag.
func (s *Server) GetTimeEntry(ctx context.Context, req GetTimeEntryRequestObject) (GetTimeEntryResponseObject, error) {
	out, err := func() (TimeEntry, error) {
		p, err := principal(ctx)
		if err != nil {
			return TimeEntry{}, err
		}
		return s.entries.view(ctx, db.New(s.entries.db), p, req.Id)
	}()
	if err != nil {
		var e *entryError
		if !errors.As(err, &e) {
			return nil, err
		}
		body := Error{Code: e.code, Message: e.msg}
		switch e.status {
		case http.StatusUnauthorized:
			return GetTimeEntry401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		case http.StatusNotFound:
			return GetTimeEntry404JSONResponse{NotFoundJSONResponse(body)}, nil
		}
		return nil, err
	}
	return GetTimeEntry200JSONResponse{Body: out, Headers: GetTimeEntry200ResponseHeaders{ETag: etag(out.Version)}}, nil
}

// CreateTimeEntry cria um lançamento manual.
func (s *Server) CreateTimeEntry(ctx context.Context, req CreateTimeEntryRequestObject) (CreateTimeEntryResponseObject, error) {
	var out TimeEntry
	err := func() error {
		p, err := principal(ctx)
		if err != nil {
			return err
		}
		if req.Body == nil {
			return invalid("corpo vazio")
		}
		n, err := normalizeNew(*req.Body)
		if err != nil {
			return err
		}
		s.prefetchIssues(ctx, p, n.JiraIssueKey)
		return s.entries.idempotent(ctx, p, req.Params.IdempotencyKey, "POST /time-entries", n, &out,
			func(q *db.Queries) (any, error) { return s.entries.create(ctx, q, p, n) })
	}()
	if err != nil {
		var e *entryError
		if !errors.As(err, &e) {
			return nil, err
		}
		body := Error{Code: e.code, Message: e.msg}
		switch e.status {
		case http.StatusBadRequest:
			return CreateTimeEntry400JSONResponse{BadRequestJSONResponse(body)}, nil
		case http.StatusUnauthorized:
			return CreateTimeEntry401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		case http.StatusConflict:
			return CreateTimeEntry409JSONResponse{ConflictJSONResponse(body)}, nil
		case http.StatusUnprocessableEntity:
			return CreateTimeEntry422JSONResponse{UnprocessableJSONResponse(body)}, nil
		}
		return nil, err
	}
	return CreateTimeEntry201JSONResponse{Body: out, Headers: CreateTimeEntry201ResponseHeaders{ETag: etag(out.Version)}}, nil
}

// CreateTimeEntries cria um lote de lançamentos, tudo ou nada.
func (s *Server) CreateTimeEntries(ctx context.Context, req CreateTimeEntriesRequestObject) (CreateTimeEntriesResponseObject, error) {
	var out TimeEntryList
	err := func() error {
		p, err := principal(ctx)
		if err != nil {
			return err
		}
		if req.Body == nil {
			return invalid("corpo vazio")
		}
		items := req.Body.Items
		if len(items) == 0 || len(items) > MaxBulkItems {
			return invalid("mande de 1 a %d itens", MaxBulkItems)
		}
		norm := make([]NewTimeEntry, len(items))
		keys := make([]*string, len(items))
		for i, it := range items {
			n, err := normalizeNew(it)
			if err != nil {
				return atIndex(err, i)
			}
			norm[i] = n
			keys[i] = n.JiraIssueKey
		}
		s.prefetchIssues(ctx, p, keys...)
		return s.entries.idempotent(ctx, p, req.Params.IdempotencyKey, "POST /time-entries/bulk", norm, &out,
			func(q *db.Queries) (any, error) {
				list := TimeEntryList{Items: make([]TimeEntry, 0, len(norm))}
				for i, n := range norm {
					e, err := s.entries.create(ctx, q, p, n)
					if err != nil {
						return nil, atIndex(err, i)
					}
					list.Items = append(list.Items, e)
				}
				return list, nil
			})
	}()
	if err != nil {
		var e *entryError
		if !errors.As(err, &e) {
			return nil, err
		}
		body := BulkError{Code: e.code, Message: e.msg, Index: e.index}
		switch e.status {
		case http.StatusBadRequest:
			return CreateTimeEntries400JSONResponse{BulkBadRequestJSONResponse(body)}, nil
		case http.StatusUnauthorized:
			return CreateTimeEntries401JSONResponse{UnauthenticatedJSONResponse{Code: e.code, Message: e.msg}}, nil
		case http.StatusConflict:
			return CreateTimeEntries409JSONResponse{BulkConflictJSONResponse(body)}, nil
		case http.StatusUnprocessableEntity:
			return CreateTimeEntries422JSONResponse{BulkUnprocessableJSONResponse(body)}, nil
		}
		return nil, err
	}
	return CreateTimeEntries201JSONResponse(out), nil
}

// UpdateTimeEntry altera horário, descrição ou alvo, conferindo o If-Match.
func (s *Server) UpdateTimeEntry(ctx context.Context, req UpdateTimeEntryRequestObject) (UpdateTimeEntryResponseObject, error) {
	var out TimeEntry
	err := func() error {
		p, err := principal(ctx)
		if err != nil {
			return err
		}
		if req.Params.IfMatch == nil || strings.TrimSpace(*req.Params.IfMatch) == "" {
			return errIfMatchRequired
		}
		if req.Body == nil {
			return invalid("corpo vazio")
		}
		patch, err := normalizePatch(*req.Body)
		if err != nil {
			return err
		}
		s.prefetchIssues(ctx, p, patch.JiraIssueKey)
		return s.entries.idempotent(ctx, p, nil, "", nil, &out, func(q *db.Queries) (any, error) {
			return s.entries.update(ctx, q, p, req.Id, *req.Params.IfMatch, patch)
		})
	}()
	if err != nil {
		var e *entryError
		if !errors.As(err, &e) {
			return nil, err
		}
		body := Error{Code: e.code, Message: e.msg}
		switch e.status {
		case http.StatusBadRequest:
			return UpdateTimeEntry400JSONResponse{BadRequestJSONResponse(body)}, nil
		case http.StatusUnauthorized:
			return UpdateTimeEntry401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		case http.StatusNotFound:
			return UpdateTimeEntry404JSONResponse{NotFoundJSONResponse(body)}, nil
		case http.StatusConflict:
			return UpdateTimeEntry409JSONResponse{ConflictJSONResponse(body)}, nil
		case http.StatusPreconditionFailed:
			return UpdateTimeEntry412JSONResponse{PreconditionFailedJSONResponse(body)}, nil
		case http.StatusUnprocessableEntity:
			return UpdateTimeEntry422JSONResponse{UnprocessableJSONResponse(body)}, nil
		case http.StatusPreconditionRequired:
			return UpdateTimeEntry428JSONResponse{PreconditionRequiredJSONResponse(body)}, nil
		}
		return nil, err
	}
	return UpdateTimeEntry200JSONResponse{Body: out, Headers: UpdateTimeEntry200ResponseHeaders{ETag: etag(out.Version)}}, nil
}

// DeleteTimeEntry exclui (logicamente) um lançamento.
func (s *Server) DeleteTimeEntry(ctx context.Context, req DeleteTimeEntryRequestObject) (DeleteTimeEntryResponseObject, error) {
	err := func() error {
		p, err := principal(ctx)
		if err != nil {
			return err
		}
		var discard struct{}
		return s.entries.idempotent(ctx, p, nil, "", nil, &discard, func(q *db.Queries) (any, error) {
			return struct{}{}, s.entries.delete(ctx, q, p, req.Id, req.Params.IfMatch)
		})
	}()
	if err != nil {
		var e *entryError
		if !errors.As(err, &e) {
			return nil, err
		}
		body := Error{Code: e.code, Message: e.msg}
		switch e.status {
		case http.StatusUnauthorized:
			return DeleteTimeEntry401JSONResponse{UnauthenticatedJSONResponse(body)}, nil
		case http.StatusNotFound:
			return DeleteTimeEntry404JSONResponse{NotFoundJSONResponse(body)}, nil
		case http.StatusConflict:
			return DeleteTimeEntry409JSONResponse{ConflictJSONResponse(body)}, nil
		case http.StatusPreconditionFailed:
			return DeleteTimeEntry412JSONResponse{PreconditionFailedJSONResponse(body)}, nil
		}
		return nil, err
	}
	return DeleteTimeEntry204Response{}, nil
}

// ---------- Regras ----------

// normalizeNew valida um lançamento novo e põe chave e horários na forma
// canônica (maiúsculas, UTC), para o hash de idempotência não depender de
// detalhes de formatação.
func normalizeNew(n NewTimeEntry) (NewTimeEntry, error) {
	key, err := normalizeIssueKey(n.JiraIssueKey)
	if err != nil {
		return n, err
	}
	n.JiraIssueKey = key
	if (n.JiraIssueKey == nil) == (n.ActivityId == nil) {
		return n, invalid("informe jiraIssueKey ou activityId, só um dos dois")
	}
	n.StartedAt, n.EndedAt = n.StartedAt.UTC(), n.EndedAt.UTC()
	if err := checkInterval(n.StartedAt, n.EndedAt); err != nil {
		return n, err
	}
	if n.Description != nil && utf8.RuneCountInString(*n.Description) > MaxDescriptionLength {
		return n, invalid("a descrição vai até %d caracteres", MaxDescriptionLength)
	}
	return n, nil
}

func normalizePatch(p TimeEntryPatch) (TimeEntryPatch, error) {
	key, err := normalizeIssueKey(p.JiraIssueKey)
	if err != nil {
		return p, err
	}
	p.JiraIssueKey = key
	if p.JiraIssueKey != nil && p.ActivityId != nil {
		return p, invalid("jiraIssueKey e activityId não podem vir juntos")
	}
	if p.Description != nil && utf8.RuneCountInString(*p.Description) > MaxDescriptionLength {
		return p, invalid("a descrição vai até %d caracteres", MaxDescriptionLength)
	}
	return p, nil
}

func normalizeIssueKey(k *string) (*string, error) {
	if k == nil {
		return nil, nil
	}
	key := strings.ToUpper(strings.TrimSpace(*k))
	if key == "" {
		return nil, nil
	}
	if !issueKeyPattern.MatchString(key) {
		return nil, invalid("chave de issue inválida: %q (use o formato PROJ-123)", *k)
	}
	return &key, nil
}

func checkInterval(start, end time.Time) error {
	if !start.Before(end) {
		return invalid("o fim precisa ser depois do início")
	}
	if end.Sub(start) > MaxEntryDuration {
		return invalid("um bloco dura no máximo %d horas", int(MaxEntryDuration.Hours()))
	}
	return nil
}

// resolveTarget transforma a chave da issue ou o id da atividade no alvo
// gravado em time_entries.
func (t *timeEntries) resolveTarget(ctx context.Context, q *db.Queries, p auth.Principal, issueKey *string, activityID *uuid.UUID) (*string, *uuid.UUID, error) {
	if issueKey != nil {
		id, err := t.issues.ResolveIssue(ctx, q, p, *issueKey)
		if errors.Is(err, ErrIssueNotFound) {
			return nil, nil, newEntryError(http.StatusUnprocessableEntity, "jira_issue_unknown",
				"a issue %s não foi encontrada; escolha pelo seletor de issues", *issueKey)
		}
		if err != nil {
			return nil, nil, err
		}
		return &id, nil, nil
	}
	a, err := q.GetActivityForEntry(ctx, db.GetActivityForEntryParams{ID: *activityID, OrganizationID: p.OrganizationID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, newEntryError(http.StatusUnprocessableEntity, "activity_unknown", "atividade não encontrada")
	}
	if err != nil {
		return nil, nil, err
	}
	if !a.Active {
		return nil, nil, newEntryError(http.StatusUnprocessableEntity, "activity_inactive",
			"a atividade %q foi desativada", a.Name)
	}
	return nil, &a.ID, nil
}

func (t *timeEntries) create(ctx context.Context, q *db.Queries, p auth.Principal, n NewTimeEntry) (TimeEntry, error) {
	issueID, activityID, err := t.resolveTarget(ctx, q, p, n.JiraIssueKey, n.ActivityId)
	if err != nil {
		return TimeEntry{}, err
	}
	desc := ""
	if n.Description != nil {
		desc = *n.Description
	}
	end := n.EndedAt
	row, err := q.CreateTimeEntry(ctx, db.CreateTimeEntryParams{
		OrganizationID: p.OrganizationID,
		UserID:         p.UserID,
		JiraIssueID:    issueID,
		ActivityID:     activityID,
		StartedAt:      n.StartedAt,
		EndedAt:        &end,
		Description:    desc,
		Source:         "manual",
	})
	if err != nil {
		return TimeEntry{}, translateDBError(err)
	}
	return t.view(ctx, q, p, row.ID)
}

func (t *timeEntries) update(ctx context.Context, q *db.Queries, p auth.Principal, id uuid.UUID, ifMatch string, patch TimeEntryPatch) (TimeEntry, error) {
	cur, err := q.LockTimeEntry(ctx, db.LockTimeEntryParams{ID: id, UserID: p.UserID})
	if errors.Is(err, pgx.ErrNoRows) {
		return TimeEntry{}, errNotFound
	}
	if err != nil {
		return TimeEntry{}, err
	}
	if !ifMatchAllows(ifMatch, cur.Version) {
		return TimeEntry{}, errVersionMismatch
	}
	if cur.Status == "approved" {
		return TimeEntry{}, errLocked
	}
	if cur.Status == "submitted" {
		return TimeEntry{}, errWeekLocked
	}

	next := db.UpdateTimeEntryParams{
		ID:          cur.ID,
		UserID:      p.UserID,
		JiraIssueID: cur.JiraIssueID,
		ActivityID:  cur.ActivityID,
		StartedAt:   cur.StartedAt,
		EndedAt:     cur.EndedAt,
		Description: cur.Description,
	}
	if patch.JiraIssueKey != nil || patch.ActivityId != nil {
		next.JiraIssueID, next.ActivityID, err = t.resolveTarget(ctx, q, p, patch.JiraIssueKey, patch.ActivityId)
		if err != nil {
			return TimeEntry{}, err
		}
	}
	if patch.StartedAt != nil {
		next.StartedAt = patch.StartedAt.UTC()
	}
	if patch.EndedAt != nil {
		if cur.EndedAt == nil {
			return TimeEntry{}, errTimerRunning
		}
		end := patch.EndedAt.UTC()
		next.EndedAt = &end
	}
	if patch.Description != nil {
		next.Description = *patch.Description
	}
	if next.EndedAt != nil {
		if err := checkInterval(next.StartedAt, *next.EndedAt); err != nil {
			return TimeEntry{}, err
		}
	} else if next.StartedAt.After(t.now()) {
		return TimeEntry{}, invalid("o timer rodando não pode começar no futuro")
	}

	if _, err := q.UpdateTimeEntry(ctx, next); err != nil {
		return TimeEntry{}, translateDBError(err)
	}
	return t.view(ctx, q, p, id)
}

func (t *timeEntries) delete(ctx context.Context, q *db.Queries, p auth.Principal, id uuid.UUID, ifMatch *string) error {
	cur, err := q.LockTimeEntry(ctx, db.LockTimeEntryParams{ID: id, UserID: p.UserID})
	if errors.Is(err, pgx.ErrNoRows) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	if ifMatch != nil && strings.TrimSpace(*ifMatch) != "" && !ifMatchAllows(*ifMatch, cur.Version) {
		return errVersionMismatch
	}
	if cur.Status == "approved" {
		return errLocked
	}
	if cur.Status == "submitted" {
		return errWeekLocked
	}
	_, err = q.SoftDeleteTimeEntry(ctx, db.SoftDeleteTimeEntryParams{ID: id, UserID: p.UserID})
	return translateDBError(err)
}

func (t *timeEntries) view(ctx context.Context, q *db.Queries, p auth.Principal, id uuid.UUID) (TimeEntry, error) {
	row, err := q.GetTimeEntryView(ctx, db.GetTimeEntryViewParams{ID: id, UserID: p.UserID})
	if errors.Is(err, pgx.ErrNoRows) {
		return TimeEntry{}, errNotFound
	}
	if err != nil {
		return TimeEntry{}, err
	}
	return toTimeEntry(row), nil
}

// translateDBError troca violações de regra do banco por erros da API.
func translateDBError(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.ConstraintName {
		case "time_entries_no_overlap":
			return errOverlap
		case "time_entries_week_locked":
			return errWeekLocked
		case "time_entries_period_closed":
			return errPeriodClosed
		}
	}
	return err
}

func atIndex(err error, i int) error {
	var e *entryError
	if !errors.As(err, &e) {
		return err
	}
	c := *e
	c.index = &i
	c.msg = fmt.Sprintf("item %d: %s", i, e.msg)
	return &c
}

func toTimeEntry(r db.GetTimeEntryViewRow) TimeEntry {
	e := r.TimeEntry
	out := TimeEntry{
		Id:          e.ID,
		StartedAt:   e.StartedAt,
		EndedAt:     e.EndedAt,
		Description: e.Description,
		Source:      TimeEntrySource(e.Source),
		Status:      TimeEntryStatus(e.Status),
		Version:     int(e.Version),
		CreatedAt:   e.CreatedAt,
		UpdatedAt:   e.UpdatedAt,
		JiraSync:    jiraSync(r),
	}
	if e.DurationMin != nil {
		d := int(*e.DurationMin)
		out.DurationMin = &d
	}
	if r.IssueKey != nil {
		out.JiraIssue = &TimeEntryIssue{Key: *r.IssueKey, Summary: deref(r.IssueSummary), ProjectKey: deref(r.IssueProjectKey)}
	}
	if e.ActivityID != nil {
		out.Activity = &TimeEntryActivity{Id: *e.ActivityID, Name: deref(r.ActivityName)}
	}
	return out
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// etag é o ETag forte de uma versão: "3".
func etag(version int) string { return strconv.Quote(strconv.Itoa(version)) }

// ifMatchAllows diz se o cabeçalho If-Match aceita a versão atual. Aceita uma
// lista separada por vírgulas, "*" e ETags fracos (W/"3").
func ifMatchAllows(header string, version int32) bool {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "*" {
			return true
		}
		part = strings.TrimPrefix(part, "W/")
		part = strings.Trim(part, `"`)
		if v, err := strconv.ParseInt(part, 10, 32); err == nil && int32(v) == version {
			return true
		}
	}
	return false
}
