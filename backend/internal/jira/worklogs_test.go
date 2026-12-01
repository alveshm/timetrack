package jira_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alveshm/timetrack/backend/internal/auth"
	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/jira"
	"github.com/alveshm/timetrack/backend/internal/queue"
	"github.com/alveshm/timetrack/backend/internal/testdb"
)

// Os lançamentos aqui são gravados direto no banco, como a API, o timer ou um
// job gravariam: o gatilho de time_entries é quem marca o envio como pendente.

// localIssue copia a issue do site falso para jira_issues.
func (e *pickerEnv) localIssue(is *fakeIssue) {
	e.t.Helper()
	if _, err := db.New(e.pool).UpsertJiraIssue(context.Background(), db.UpsertJiraIssueParams{
		OrganizationID: e.org, JiraIssueID: is.id, Key: is.key, Summary: is.summary,
		ProjectKey: is.project, ProjectName: "Projeto " + is.project, IssueType: "Tarefa",
		StatusCategory: is.category, UpdatedAt: time.Now(),
	}); err != nil {
		e.t.Fatal(err)
	}
}

// entry grava um bloco fechado na issue.
func (e *pickerEnv) entry(p auth.Principal, is *fakeIssue, start, end time.Time, desc string) uuid.UUID {
	e.t.Helper()
	var id uuid.UUID
	if err := e.pool.QueryRow(context.Background(),
		`INSERT INTO time_entries (organization_id, user_id, jira_issue_id, started_at, ended_at, description)
		 VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		e.org, p.UserID, is.id, start, end, desc).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *pickerEnv) exec(sql string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(context.Background(), sql, args...); err != nil {
		e.t.Fatal(err)
	}
}

type linkRow struct {
	status, code, lastError string
	worklogID, issueID      *string
	attempts                int
}

func (e *pickerEnv) link(entryID uuid.UUID) (linkRow, bool) {
	e.t.Helper()
	var l linkRow
	err := e.pool.QueryRow(context.Background(),
		`SELECT sync_status, error_code, last_error, external_id, external_parent_id, attempts
		 FROM external_links WHERE time_entry_id = $1`, entryID).
		Scan(&l.status, &l.code, &l.lastError, &l.worklogID, &l.issueID, &l.attempts)
	if err != nil {
		return l, false
	}
	return l, true
}

func (e *pickerEnv) wantLink(entryID uuid.UUID, status, code string) linkRow {
	e.t.Helper()
	l, ok := e.link(entryID)
	if !ok {
		e.t.Fatalf("lançamento %s sem linha em external_links", entryID)
	}
	if l.status != status || l.code != code {
		e.t.Fatalf("envio = %s/%q (%s), quer %s/%q", l.status, l.code, l.lastError, status, code)
	}
	return l
}

func (e *pickerEnv) sync(entryID uuid.UUID) jira.SyncResult {
	e.t.Helper()
	res, err := e.svc.SyncEntry(context.Background(), entryID, false)
	if err != nil {
		e.t.Fatalf("SyncEntry: %v", err)
	}
	return res
}

// wl é o retrato de um worklog para comparar.
func wl(w fakeWorklog) string {
	return w.author + " " + w.started.UTC().Format(time.RFC3339) + " " + time.Duration(w.seconds*int(time.Second)).String() + " " + w.comment
}

func day(h, m int) time.Time { return time.Date(2026, 12, 1, h, m, 0, 0, time.UTC) }

func TestWorklogFollowsTheEntry(t *testing.T) {
	e := newPickerEnv(t)
	ana := e.person("ana@empresa.com", "acc-ana")
	a := e.fake.addIssue("PROJ-1", "Primeira", "indeterminate", "")
	b := e.fake.addIssue("PROJ-2", "Segunda", "indeterminate", "")
	e.localIssue(a)
	e.localIssue(b)

	id := e.entry(ana, a, day(12, 0), day(13, 30), "revisão do contrato")
	e.wantLink(id, "pending", "")

	// Criar: worklog com a conta de quem lançou, mesmo início e tempo.
	if res := e.sync(id); res.Status != "synced" {
		t.Fatalf("criar: %+v", res)
	}
	got := e.fake.worklogsOf(a.id)
	if len(got) != 1 || wl(got[0]) != "acc-ana 2026-12-01T12:00:00Z 1h30m0s revisão do contrato" || got[0].entryID != id.String() {
		t.Fatalf("worklogs em PROJ-1: %+v", got)
	}
	l := e.wantLink(id, "synced", "")
	if l.worklogID == nil || *l.worklogID != got[0].id || l.issueID == nil || *l.issueID != a.id {
		t.Fatalf("link: %+v", l)
	}
	// Sincronizado não chama o Jira de novo.
	before := len(e.fake.calls())
	e.sync(id)
	if len(e.fake.calls()) != before {
		t.Fatal("chamou o Jira para um lançamento já enviado")
	}

	// Mudar só o status (aprovação) não reenvia.
	e.exec(`UPDATE time_entries SET status = 'submitted' WHERE id = $1`, id)
	e.wantLink(id, "synced", "")
	e.exec(`UPDATE time_entries SET status = 'draft' WHERE id = $1`, id)

	// Editar: o mesmo worklog muda (PUT), sem criar outro.
	e.exec(`UPDATE time_entries SET started_at = $2, ended_at = $3, description = '' WHERE id = $1`, id, day(14, 0), day(14, 45))
	e.wantLink(id, "pending", "")
	e.sync(id)
	got = e.fake.worklogsOf(a.id)
	if len(got) != 1 || wl(got[0]) != "acc-ana 2026-12-01T14:00:00Z 45m0s " {
		t.Fatalf("depois de editar: %+v", got)
	}
	e.wantLink(id, "synced", "")

	// Trocar de issue: sai de PROJ-1 e entra em PROJ-2.
	e.exec(`UPDATE time_entries SET jira_issue_id = $2 WHERE id = $1`, id, b.id)
	e.sync(id)
	if n := len(e.fake.worklogsOf(a.id)); n != 0 {
		t.Fatalf("PROJ-1 ficou com %d worklogs", n)
	}
	got = e.fake.worklogsOf(b.id)
	if len(got) != 1 || wl(got[0]) != "acc-ana 2026-12-01T14:00:00Z 45m0s " {
		t.Fatalf("PROJ-2: %+v", got)
	}

	// Apagar: o worklog sai do Jira.
	e.exec(`UPDATE time_entries SET deleted_at = now() WHERE id = $1`, id)
	e.sync(id)
	if n := len(e.fake.worklogsOf(b.id)); n != 0 {
		t.Fatalf("PROJ-2 ficou com %d worklogs depois de apagar", n)
	}
	l = e.wantLink(id, "synced", "")
	if l.worklogID != nil {
		t.Fatalf("link ainda aponta para o worklog %s", *l.worklogID)
	}
}

func TestOnlyClosedIssueEntriesAreSent(t *testing.T) {
	e := newPickerEnv(t)
	ana := e.person("ana@empresa.com", "acc-ana")
	a := e.fake.addIssue("PROJ-1", "Primeira", "indeterminate", "")
	e.localIssue(a)
	ctx := context.Background()

	// Atividade interna: nada vai ao Jira.
	var act, actEntry uuid.UUID
	if err := e.pool.QueryRow(ctx, `INSERT INTO activities (organization_id, name) VALUES ($1, 'Treinamento') RETURNING id`, e.org).Scan(&act); err != nil {
		t.Fatal(err)
	}
	if err := e.pool.QueryRow(ctx, `INSERT INTO time_entries (organization_id, user_id, activity_id, started_at, ended_at)
		VALUES ($1, $2, $3, $4, $5) RETURNING id`, e.org, ana.UserID, act, day(8, 0), day(9, 0)).Scan(&actEntry); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.link(actEntry); ok {
		t.Fatal("atividade interna entrou na fila do Jira")
	}

	// Trecho do timer rodando: só entra quando fecha.
	var timerEntry uuid.UUID
	if err := e.pool.QueryRow(ctx, `INSERT INTO time_entries (organization_id, user_id, jira_issue_id, started_at, source)
		VALUES ($1, $2, $3, $4, 'timer') RETURNING id`, e.org, ana.UserID, a.id, day(10, 0)).Scan(&timerEntry); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.link(timerEntry); ok {
		t.Fatal("trecho aberto do timer entrou na fila")
	}
	e.exec(`UPDATE time_entries SET ended_at = $2 WHERE id = $1`, timerEntry, day(10, 25).Add(20*time.Second))
	e.wantLink(timerEntry, "pending", "")
	e.sync(timerEntry)
	if got := e.fake.worklogsOf(a.id); len(got) != 1 || got[0].seconds != 25*60 {
		t.Fatalf("worklog do timer: %+v (o tempo vai em minutos inteiros, como duration_min)", got)
	}

	// Menos de 1 minuto o Jira não aceita.
	short := e.entry(ana, a, day(11, 0), day(11, 0).Add(20*time.Second), "")
	if res := e.sync(short); res.Status != "failed" || res.ErrorCode != jira.SyncErrTooShort {
		t.Fatalf("bloco curto: %+v", res)
	}

	// Trocar de issue para atividade apaga o worklog.
	e.exec(`UPDATE time_entries SET jira_issue_id = NULL, activity_id = $2 WHERE id = $1`, timerEntry, act)
	e.wantLink(timerEntry, "pending", "")
	e.sync(timerEntry)
	if n := len(e.fake.worklogsOf(a.id)); n != 0 {
		t.Fatalf("worklog ficou no Jira depois de trocar para atividade: %d", n)
	}
}

func TestLostCreateResponseDoesNotDuplicate(t *testing.T) {
	e := newPickerEnv(t)
	ana := e.person("ana@empresa.com", "acc-ana")
	a := e.fake.addIssue("PROJ-1", "Primeira", "indeterminate", "")
	e.localIssue(a)
	id := e.entry(ana, a, day(12, 0), day(13, 0), "x")

	e.fake.mu.Lock()
	e.fake.loseCreate = 1
	e.fake.mu.Unlock()
	res, err := e.svc.SyncEntry(context.Background(), id, false)
	var transient *jira.TransientError
	if !errors.As(err, &transient) || res.Status != "pending" {
		t.Fatalf("resposta perdida: %+v %v", res, err)
	}
	l := e.wantLink(id, "pending", jira.SyncErrUnavailable)
	if l.attempts != 1 || !strings.Contains(l.lastError, "500") {
		t.Fatalf("tentativa não registrada: %+v", l)
	}

	// A próxima tentativa acha o worklog pela propriedade e não cria outro.
	e.sync(id)
	got := e.fake.worklogsOf(a.id)
	if len(got) != 1 {
		t.Fatalf("worklogs: %d, quer 1", len(got))
	}
	l = e.wantLink(id, "synced", "")
	if l.worklogID == nil || *l.worklogID != got[0].id || l.attempts != 0 {
		t.Fatalf("link: %+v", l)
	}
}

func TestWorklogDeletedInJiraIsRecreated(t *testing.T) {
	e := newPickerEnv(t)
	ana := e.person("ana@empresa.com", "acc-ana")
	a := e.fake.addIssue("PROJ-1", "Primeira", "indeterminate", "")
	e.localIssue(a)
	id := e.entry(ana, a, day(12, 0), day(13, 0), "x")
	e.sync(id)
	e.fake.removeWorklog(e.fake.worklogsOf(a.id)[0].id)

	// Reenviar (o botão da tela) refaz o worklog: o sistema é a fonte da verdade.
	if _, err := db.New(e.pool).RetryWorklog(context.Background(), db.RetryWorklogParams{TimeEntryID: id, UserID: ana.UserID}); err != nil {
		t.Fatal(err)
	}
	e.sync(id)
	if got := e.fake.worklogsOf(a.id); len(got) != 1 || wl(got[0]) != "acc-ana 2026-12-01T12:00:00Z 1h0m0s x" {
		t.Fatalf("depois de reenviar: %+v", got)
	}
	e.wantLink(id, "synced", "")
}

func TestPermanentFailuresStopAndReconnectRetries(t *testing.T) {
	e := newPickerEnv(t)
	ana := e.person("ana@empresa.com", "acc-ana")
	bia := e.person("bia@empresa.com", "") // sem Jira
	caio := e.person("caio@empresa.com", "acc-caio")
	a := e.fake.addIssue("PROJ-1", "Primeira", "indeterminate", "")
	hidden := e.fake.addIssue("SEC-1", "Secreta", "indeterminate", "", "acc-ana")
	e.localIssue(a)
	e.localIssue(hidden)
	q := db.New(e.pool)
	ctx := context.Background()

	// Sem conexão: para com not_connected e volta sozinho quando ela conecta.
	biaEntry := e.entry(bia, a, day(9, 0), day(10, 0), "")
	if res := e.sync(biaEntry); res.Status != "failed" || res.ErrorCode != jira.SyncErrNotConnected {
		t.Fatalf("sem conexão: %+v", res)
	}
	if n, err := q.RequeueReconnectedWorklogs(ctx); err != nil || n != 0 {
		t.Fatalf("requeue sem conexão: %d %v", n, err)
	}
	at, rt := e.fake.grant("acc-bia")
	if err := jira.ConnectForTest(ctx, e.svc, bia, "cloud-1", siteURL, "acc-bia", at, rt); err != nil {
		t.Fatal(err)
	}
	if n, err := q.RequeueReconnectedWorklogs(ctx); err != nil || n != 1 {
		t.Fatalf("requeue depois de conectar: %d %v", n, err)
	}
	e.sync(biaEntry)
	if got := e.fake.worklogsOf(a.id); len(got) != 1 || got[0].author != "acc-bia" {
		t.Fatalf("worklog da Bia: %+v", got)
	}

	// Issue que a pessoa não enxerga: issue_not_found, sem nova tentativa.
	anaEntry := e.entry(ana, hidden, day(9, 0), day(10, 0), "")
	if res := e.sync(anaEntry); res.Status != "failed" || res.ErrorCode != jira.SyncErrIssueNotFound {
		t.Fatalf("issue escondida: %+v", res)
	}

	// O Jira proíbe registrar horas: forbidden.
	e.fake.mu.Lock()
	e.fake.noWorklogFor = []string{"acc-caio"}
	e.fake.mu.Unlock()
	caioEntry := e.entry(caio, a, day(9, 0), day(10, 0), "")
	if res := e.sync(caioEntry); res.Status != "failed" || res.ErrorCode != jira.SyncErrForbidden {
		t.Fatalf("sem permissão: %+v", res)
	}

	// Editar um bloco parado tenta de novo.
	e.fake.mu.Lock()
	e.fake.noWorklogFor = nil
	e.fake.mu.Unlock()
	e.exec(`UPDATE time_entries SET description = 'de novo' WHERE id = $1`, caioEntry)
	e.wantLink(caioEntry, "pending", "")
	if res := e.sync(caioEntry); res.Status != "synced" {
		t.Fatalf("depois de editar: %+v", res)
	}

	// Jira fora do ar: pendente enquanto há tentativas; failed na última.
	e.fake.mu.Lock()
	e.fake.wlErr = 2
	e.fake.mu.Unlock()
	down := e.entry(ana, a, day(11, 0), day(12, 0), "")
	if _, err := e.svc.SyncEntry(ctx, down, false); err == nil {
		t.Fatal("Jira fora do ar não devolveu erro para a fila repetir")
	}
	e.wantLink(down, "pending", jira.SyncErrUnavailable)
	if res, err := e.svc.SyncEntry(ctx, down, true); err != nil || res.Status != "failed" || res.ErrorCode != jira.SyncErrUnavailable {
		t.Fatalf("última tentativa: %+v %v", res, err)
	}
}

// Se o lançamento muda enquanto o Jira responde, o envio não marca como
// enviado uma versão velha: ele fica pendente e sai de novo.
func TestEntryChangedDuringSyncStaysPending(t *testing.T) {
	e := newPickerEnv(t)
	ana := e.person("ana@empresa.com", "acc-ana")
	a := e.fake.addIssue("PROJ-1", "Primeira", "indeterminate", "")
	e.localIssue(a)
	id := e.entry(ana, a, day(12, 0), day(13, 0), "antes")

	once := true
	e.fake.onWorklog = func(method string) {
		if method == "POST" && once {
			once = false
			e.exec(`UPDATE time_entries SET description = 'depois' WHERE id = $1`, id)
		}
	}
	if res := e.sync(id); res.Status != "pending" {
		t.Fatalf("mudou no meio: %+v", res)
	}
	e.sync(id)
	got := e.fake.worklogsOf(a.id)
	if len(got) != 1 || got[0].comment != "depois" {
		t.Fatalf("worklogs: %+v", got)
	}
	e.wantLink(id, "synced", "")
	calls := e.fake.calls()
	if slices.Index(calls, "POST "+a.id+"/") < 0 || slices.Index(calls, "PUT "+a.id+"/"+got[0].id) < 0 {
		t.Fatalf("chamadas: %v", calls)
	}
}

// Ponta a ponta: o worker de verdade (fila River) acha o pendente e envia.
func TestWorkerSendsPendingWorklogs(t *testing.T) {
	e := newPickerEnv(t)
	ana := e.person("ana@empresa.com", "acc-ana")
	a := e.fake.addIssue("PROJ-1", "Primeira", "indeterminate", "")
	e.localIssue(a)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	worker, err := queue.NewWorkerClient(e.pool, queue.Config{
		Logger:                  testdb.Logger(),
		HeartbeatInterval:       time.Hour,
		Jira:                    e.svc,
		WorklogDispatchInterval: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = worker.Stop(stopCtx)
	})

	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for !ok() {
			select {
			case <-ctx.Done():
				t.Fatalf("esperando %s", what)
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
	id := e.entry(ana, a, day(12, 0), day(13, 0), "pelo worker")
	waitFor("o worklog no Jira", func() bool {
		l, _ := e.link(id)
		return l.status == "synced"
	})
	e.exec(`UPDATE time_entries SET ended_at = $2 WHERE id = $1`, id, day(13, 15))
	waitFor("a edição no Jira", func() bool {
		got := e.fake.worklogsOf(a.id)
		return len(got) == 1 && got[0].seconds == 75*60
	})
	waitFor("o envio marcado como feito", func() bool {
		l, _ := e.link(id)
		return l.status == "synced"
	})
}
