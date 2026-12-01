package jira

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alveshm/timetrack/backend/internal/db"
)

// Envio de worklogs (M13): cada lançamento numa issue vira um worklog na
// issue, criado com a conta de quem lançou. O gatilho de time_entries marca o
// lançamento como pendente em external_links (a caixa de saída); o worker
// chama SyncEntry para cada pendente.

// WorklogProperty é a propriedade gravada em cada worklog criado pelo sistema,
// com o id do lançamento. Serve para achar o worklog quando o POST chegou ao
// Jira mas a resposta não chegou aqui, em vez de criar outro.
const WorklogProperty = "timetrack"

// Códigos de erro de um envio (external_links.error_code), iguais ao enum
// JiraSyncErrorCode do contrato.
const (
	SyncErrNotConfigured = "not_configured"
	SyncErrNotConnected  = "not_connected"
	SyncErrNeedsReauth   = "needs_reauth"
	SyncErrIssueNotFound = "issue_not_found"
	SyncErrForbidden     = "forbidden"
	SyncErrRejected      = "rejected"
	SyncErrTooShort      = "too_short"
	SyncErrUnavailable   = "jira_unavailable"
)

// Worklog é o que o sistema manda ao Jira de um lançamento.
type Worklog struct {
	Started     time.Time
	TimeSpent   time.Duration
	Description string
	// EntryID vai na propriedade WorklogProperty (só na criação).
	EntryID uuid.UUID
}

// jiraTimeLayout é o formato de "started" que o Jira aceita.
const jiraTimeLayout = "2006-01-02T15:04:05.000-0700"

func (w Worklog) body(create bool) map[string]any {
	b := map[string]any{
		"started":          w.Started.UTC().Format(jiraTimeLayout),
		"timeSpentSeconds": int64(w.TimeSpent / time.Second),
		"comment":          adfText(w.Description),
	}
	if create {
		b["properties"] = []map[string]any{{"key": WorklogProperty, "value": map[string]string{"entryId": w.EntryID.String()}}}
	}
	return b
}

// adfText é o texto no formato de documento da Atlassian (ADF), que a API v3
// exige no comentário. Texto vazio vira um parágrafo vazio, para a edição
// limpar um comentário que existia.
func adfText(s string) map[string]any {
	p := map[string]any{"type": "paragraph", "content": []any{}}
	if s != "" {
		p["content"] = []any{map[string]any{"type": "text", "text": s}}
	}
	return map[string]any{"type": "doc", "version": 1, "content": []any{p}}
}

func worklogPath(issueID, worklogID string) string {
	p := "/rest/api/3/issue/" + url.PathEscape(issueID) + "/worklog"
	if worklogID != "" {
		p += "/" + url.PathEscape(worklogID)
	}
	return p
}

// Os worklogs não mexem na estimativa restante nem avisam quem acompanha a
// issue: o lançamento de horas não é uma atualização da issue.
func worklogQuery() url.Values {
	return url.Values{"notifyUsers": {"false"}, "adjustEstimate": {"auto"}}
}

// CreateWorklog cria o worklog na issue e devolve o id dele.
func (c *Client) CreateWorklog(ctx context.Context, issueID string, w Worklog) (string, error) {
	var out struct {
		ID string `json:"id"`
	}
	if err := c.Do(ctx, http.MethodPost, worklogPath(issueID, ""), worklogQuery(), w.body(true), &out); err != nil {
		return "", err
	}
	if out.ID == "" {
		return "", fmt.Errorf("jira: criação de worklog sem id na resposta")
	}
	return out.ID, nil
}

// UpdateWorklog troca início, tempo e comentário de um worklog.
func (c *Client) UpdateWorklog(ctx context.Context, issueID, worklogID string, w Worklog) error {
	return c.Do(ctx, http.MethodPut, worklogPath(issueID, worklogID), worklogQuery(), w.body(false), nil)
}

// DeleteWorklog apaga um worklog. Um worklog que já não existe não é erro.
func (c *Client) DeleteWorklog(ctx context.Context, issueID, worklogID string) error {
	err := c.Do(ctx, http.MethodDelete, worklogPath(issueID, worklogID), worklogQuery(), nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// FindWorklog procura na issue o worklog criado para o lançamento (pela
// propriedade WorklogProperty). Devolve "" quando não há.
func (c *Client) FindWorklog(ctx context.Context, issueID string, entryID uuid.UUID) (string, error) {
	const pageSize = 1000
	for startAt := 0; startAt < 20*pageSize; startAt += pageSize {
		var page struct {
			Total    int `json:"total"`
			Worklogs []struct {
				ID         string `json:"id"`
				Properties []struct {
					Key   string `json:"key"`
					Value struct {
						EntryID string `json:"entryId"`
					} `json:"value"`
				} `json:"properties"`
			} `json:"worklogs"`
		}
		q := url.Values{"startAt": {strconv.Itoa(startAt)}, "maxResults": {strconv.Itoa(pageSize)}, "expand": {"properties"}}
		if err := c.Do(ctx, http.MethodGet, worklogPath(issueID, ""), q, nil, &page); err != nil {
			return "", err
		}
		for _, w := range page.Worklogs {
			for _, p := range w.Properties {
				if p.Key == WorklogProperty && p.Value.EntryID == entryID.String() {
					return w.ID, nil
				}
			}
		}
		if len(page.Worklogs) == 0 || startAt+len(page.Worklogs) >= page.Total {
			return "", nil
		}
	}
	return "", nil
}

// SyncResult diz como terminou um envio.
type SyncResult struct {
	// Status é o sync_status gravado: synced, pending (o lançamento mudou no
	// meio e vai de novo) ou failed.
	Status string
	// ErrorCode é o motivo quando Status é failed.
	ErrorCode string
}

// TransientError é uma falha que vale tentar de novo (Jira fora, rede,
// limite de chamadas). O worker devolve o erro para a fila repetir com
// intervalo crescente.
type TransientError struct{ Err error }

func (e *TransientError) Error() string { return e.Err.Error() }
func (e *TransientError) Unwrap() error { return e.Err }

// SyncEntry leva ao Jira o estado atual do lançamento: cria, altera, move de
// issue ou apaga o worklog. lastAttempt diz se esta é a última tentativa da
// fila; nela uma falha passageira vira failed em vez de ficar pendente.
//
// Erros permanentes (sem conexão, issue inexistente, Jira recusou) ficam
// gravados como failed e não voltam como erro. Falhas passageiras voltam como
// *TransientError, gravadas em last_error com o lançamento ainda pendente.
func (s *Service) SyncEntry(ctx context.Context, entryID uuid.UUID, lastAttempt bool) (SyncResult, error) {
	q := s.q
	st, err := q.GetWorklogSyncState(ctx, entryID)
	if errors.Is(err, pgx.ErrNoRows) {
		return SyncResult{}, nil
	}
	if err != nil {
		return SyncResult{}, err
	}
	if st.SyncStatus != "pending" {
		return SyncResult{Status: st.SyncStatus}, nil
	}

	want := st.DeletedAt == nil && st.JiraIssueID != nil && st.EndedAt != nil
	// O worklog pode estar em: nenhum lugar; external_parent_id sem id (um
	// POST pode ter chegado); ou external_parent_id + external_id.
	cur := worklogRef{issueID: deref(st.ExternalParentID), worklogID: deref(st.ExternalID)}
	if !want && cur.issueID == "" {
		return s.finish(ctx, entryID, st.Version)
	}

	w := Worklog{EntryID: entryID, Description: st.Description}
	if want {
		w.Started = st.StartedAt
		w.TimeSpent = st.EndedAt.Sub(st.StartedAt).Round(time.Minute)
		if w.TimeSpent < time.Minute {
			return s.failSync(ctx, entryID, st.Version, SyncErrTooShort, "o Jira não aceita worklog com menos de 1 minuto")
		}
	}

	c, err := s.Client(ctx, st.UserID)
	if err != nil {
		return s.handle(ctx, entryID, st.Version, lastAttempt, err)
	}

	if cur.issueID != "" && cur.worklogID == "" {
		// A criação anterior não terminou aqui: o worklog pode ter sido criado.
		id, err := c.FindWorklog(ctx, cur.issueID, entryID)
		if err != nil && !IsNotFound(err) {
			return s.handle(ctx, entryID, st.Version, lastAttempt, err)
		}
		if id == "" {
			cur.issueID = ""
		}
		cur.worklogID = id
		if err := s.setTarget(ctx, entryID, cur); err != nil {
			return SyncResult{}, err
		}
	}

	// Apagado, trocou para atividade ou trocou de issue: o worklog atual sai.
	if cur.worklogID != "" && (!want || cur.issueID != *st.JiraIssueID) {
		if err := c.DeleteWorklog(ctx, cur.issueID, cur.worklogID); err != nil {
			return s.handle(ctx, entryID, st.Version, lastAttempt, err)
		}
		cur = worklogRef{}
		if err := s.setTarget(ctx, entryID, cur); err != nil {
			return SyncResult{}, err
		}
	}
	if !want {
		return s.finish(ctx, entryID, st.Version)
	}

	issueID := *st.JiraIssueID
	if cur.worklogID != "" {
		err := c.UpdateWorklog(ctx, issueID, cur.worklogID, w)
		if err == nil {
			return s.finish(ctx, entryID, st.Version)
		}
		if !IsNotFound(err) {
			return s.handle(ctx, entryID, st.Version, lastAttempt, err)
		}
		// Apagaram o worklog no Jira: cria de novo (a fonte da verdade é aqui).
		if _, ierr := c.GetIssue(ctx, issueID); ierr != nil {
			return s.handle(ctx, entryID, st.Version, lastAttempt, ierr)
		}
		cur = worklogRef{}
	}

	// Grava a issue antes do POST: se a resposta se perder, a próxima
	// tentativa procura o worklog em vez de criar outro.
	if err := s.setTarget(ctx, entryID, worklogRef{issueID: issueID}); err != nil {
		return SyncResult{}, err
	}
	id, err := c.CreateWorklog(ctx, issueID, w)
	if err != nil {
		return s.handle(ctx, entryID, st.Version, lastAttempt, err)
	}
	if err := s.setTarget(ctx, entryID, worklogRef{issueID: issueID, worklogID: id}); err != nil {
		return SyncResult{}, err
	}
	return s.finish(ctx, entryID, st.Version)
}

type worklogRef struct{ issueID, worklogID string }

func (s *Service) setTarget(ctx context.Context, entryID uuid.UUID, r worklogRef) error {
	return s.q.SetWorklogTarget(ctx, db.SetWorklogTargetParams{
		TimeEntryID:      entryID,
		ExternalID:       nilIfEmpty(r.worklogID),
		ExternalParentID: nilIfEmpty(r.issueID),
	})
}

func (s *Service) finish(ctx context.Context, entryID uuid.UUID, version int32) (SyncResult, error) {
	status, err := s.q.MarkWorklogSynced(ctx, db.MarkWorklogSyncedParams{TimeEntryID: entryID, Version: version})
	if err != nil {
		return SyncResult{}, err
	}
	return SyncResult{Status: status}, nil
}

func (s *Service) failSync(ctx context.Context, entryID uuid.UUID, version int32, code, msg string) (SyncResult, error) {
	if err := s.q.MarkWorklogFailed(ctx, db.MarkWorklogFailedParams{
		TimeEntryID: entryID, Version: version, ErrorCode: code, LastError: msg,
	}); err != nil {
		return SyncResult{}, err
	}
	s.logger.WarnContext(ctx, "worklog não enviado ao Jira", "entry_id", entryID, "code", code, "err", msg)
	return SyncResult{Status: "failed", ErrorCode: code}, nil
}

// handle classifica um erro do Jira: permanente vira failed; passageiro fica
// pendente (ou failed na última tentativa) e volta como *TransientError.
func (s *Service) handle(ctx context.Context, entryID uuid.UUID, version int32, lastAttempt bool, err error) (SyncResult, error) {
	if code, msg, permanent := classify(err); permanent {
		return s.failSync(ctx, entryID, version, code, msg)
	}
	if ctx.Err() != nil {
		return SyncResult{}, err
	}
	if lastAttempt {
		return s.failSync(ctx, entryID, version, SyncErrUnavailable, err.Error())
	}
	if uerr := s.q.MarkWorklogAttemptFailed(ctx, db.MarkWorklogAttemptFailedParams{
		TimeEntryID: entryID, ErrorCode: SyncErrUnavailable, LastError: err.Error(),
	}); uerr != nil {
		return SyncResult{}, uerr
	}
	return SyncResult{Status: "pending", ErrorCode: SyncErrUnavailable}, &TransientError{Err: err}
}

func classify(err error) (code, msg string, permanent bool) {
	switch {
	case errors.Is(err, ErrNotConfigured):
		return SyncErrNotConfigured, "a integração com o Jira não está configurada", true
	case errors.Is(err, ErrNotConnected):
		return SyncErrNotConnected, "conecte o Jira para enviar as horas", true
	case errors.Is(err, ErrNeedsReauth):
		return SyncErrNeedsReauth, "o Jira pediu para conectar de novo", true
	case errors.Is(err, ErrIssueNotFound):
		return SyncErrIssueNotFound, "a issue não existe mais ou você perdeu o acesso a ela no Jira", true
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return "", "", false
	}
	switch {
	case apiErr.StatusCode == http.StatusNotFound:
		return SyncErrIssueNotFound, "a issue não existe mais ou você perdeu o acesso a ela no Jira", true
	case apiErr.StatusCode == http.StatusForbidden || apiErr.StatusCode == http.StatusUnauthorized:
		return SyncErrForbidden, "o Jira não deixou registrar horas nesta issue: " + apiErr.Error(), true
	case apiErr.StatusCode == http.StatusTooManyRequests || apiErr.StatusCode >= 500:
		return "", "", false
	case apiErr.StatusCode >= 400:
		return SyncErrRejected, apiErr.Error(), true
	}
	return "", "", false
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
