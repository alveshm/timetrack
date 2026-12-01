package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/testdb"
)

func TestMain(m *testing.M) { testdb.Main(m) }

// fixture cria uma organização, uma pessoa, uma atividade e uma issue.
type fixture struct {
	q        *db.Queries
	org      db.Organization
	user     db.User
	activity db.Activity
	issueID  string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	ctx := context.Background()
	q := db.New(testdb.New(t))

	org, err := q.CreateOrganization(ctx, db.CreateOrganizationParams{Name: "Acme", DefaultTimezone: "America/Sao_Paulo"})
	if err != nil {
		t.Fatal(err)
	}
	user := createUser(t, q, org.ID, "ana@acme.com")
	activity, err := q.CreateActivity(ctx, db.CreateActivityParams{OrganizationID: org.ID, Name: "Reunião interna"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = q.UpsertJiraIssue(ctx, db.UpsertJiraIssueParams{
		OrganizationID: org.ID, JiraIssueID: "10001", Key: "TT-1", Summary: "Primeira issue",
		ProjectKey: "TT", ProjectName: "Timetrack", IssueType: "Task", StatusCategory: "indeterminate",
		UpdatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return fixture{q: q, org: org, user: user, activity: activity, issueID: "10001"}
}

func createUser(t *testing.T, q *db.Queries, orgID uuid.UUID, email string) db.User {
	t.Helper()
	u, err := q.CreateUser(context.Background(), db.CreateUserParams{
		OrganizationID: orgID, Email: email, Name: email, Timezone: "America/Sao_Paulo", Role: "member",
	})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// entry monta um lançamento numa issue entre start e end (end zero = timer aberto).
func (f fixture) entry(userID uuid.UUID, start, end time.Time) db.CreateTimeEntryParams {
	p := db.CreateTimeEntryParams{
		OrganizationID: f.org.ID, UserID: userID, JiraIssueID: &f.issueID,
		StartedAt: start, Source: "manual",
	}
	if end.IsZero() {
		p.Source = "timer"
	} else {
		p.EndedAt = &end
	}
	return p
}

var day = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

func at(h, m int) time.Time {
	return day.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
}

func TestCreateTimeEntryComputesDuration(t *testing.T) {
	f := newFixture(t)
	e, err := f.q.CreateTimeEntry(context.Background(), f.entry(f.user.ID, at(9, 0), at(10, 30)))
	if err != nil {
		t.Fatal(err)
	}
	if e.DurationMin == nil || *e.DurationMin != 90 {
		t.Fatalf("duration_min = %v, quero 90", e.DurationMin)
	}
	if e.ID.Version() != 7 {
		t.Fatalf("id deveria ser UUID v7, veio versão %d", e.ID.Version())
	}
	if e.Status != "draft" {
		t.Fatalf("status = %q, quero draft", e.Status)
	}
}

func TestTimeEntryConstraints(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	if _, err := f.q.CreateTimeEntry(ctx, f.entry(f.user.ID, at(9, 0), at(10, 0))); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		p    func() db.CreateTimeEntryParams
		code string
		cons string
	}{
		{
			name: "sobreposição com outro bloco da mesma pessoa",
			p:    func() db.CreateTimeEntryParams { return f.entry(f.user.ID, at(9, 30), at(11, 0)) },
			code: "23P01", cons: "time_entries_no_overlap",
		},
		{
			name: "fim antes do início",
			p:    func() db.CreateTimeEntryParams { return f.entry(f.user.ID, at(12, 0), at(11, 0)) },
			code: "23514", cons: "time_entries_ends_after_start",
		},
		{
			name: "issue e atividade ao mesmo tempo",
			p: func() db.CreateTimeEntryParams {
				p := f.entry(f.user.ID, at(13, 0), at(14, 0))
				p.ActivityID = &f.activity.ID
				return p
			},
			code: "23514", cons: "time_entries_one_target",
		},
		{
			name: "sem issue nem atividade",
			p: func() db.CreateTimeEntryParams {
				p := f.entry(f.user.ID, at(13, 0), at(14, 0))
				p.JiraIssueID = nil
				return p
			},
			code: "23514", cons: "time_entries_one_target",
		},
		{
			name: "bloco manual sem fim",
			p: func() db.CreateTimeEntryParams {
				p := f.entry(f.user.ID, at(13, 0), time.Time{})
				p.Source = "manual"
				return p
			},
			code: "23514", cons: "time_entries_open_only_timer",
		},
		{
			name: "issue que não está na cópia local",
			p: func() db.CreateTimeEntryParams {
				p := f.entry(f.user.ID, at(13, 0), at(14, 0))
				other := "99999"
				p.JiraIssueID = &other
				return p
			},
			code: "23503", cons: "time_entries_organization_id_jira_issue_id_fkey",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := f.q.CreateTimeEntry(ctx, tt.p())
			assertPgError(t, err, tt.code, tt.cons)
		})
	}

	// Encostar no fim do bloco anterior é permitido: o intervalo é [início, fim).
	if _, err := f.q.CreateTimeEntry(ctx, f.entry(f.user.ID, at(10, 0), at(10, 15))); err != nil {
		t.Fatalf("bloco encostado: %v", err)
	}
	// Outra pessoa pode lançar no mesmo horário.
	bia := createUser(t, f.q, f.org.ID, "bia@acme.com")
	if _, err := f.q.CreateTimeEntry(ctx, f.entry(bia.ID, at(9, 0), at(10, 0))); err != nil {
		t.Fatalf("outra pessoa no mesmo horário: %v", err)
	}
}

func TestDeletedEntryFreesTheSlot(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	e, err := f.q.CreateTimeEntry(ctx, f.entry(f.user.ID, at(9, 0), at(10, 0)))
	if err != nil {
		t.Fatal(err)
	}
	n, err := f.q.SoftDeleteTimeEntry(ctx, db.SoftDeleteTimeEntryParams{ID: e.ID, UserID: f.user.ID})
	if err != nil || n != 1 {
		t.Fatalf("soft delete: n=%d err=%v", n, err)
	}
	if _, err := f.q.GetTimeEntry(ctx, db.GetTimeEntryParams{ID: e.ID, UserID: f.user.ID}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("lançamento apagado ainda aparece: %v", err)
	}
	if _, err := f.q.CreateTimeEntry(ctx, f.entry(f.user.ID, at(9, 0), at(10, 0))); err != nil {
		t.Fatalf("o horário de um bloco apagado deveria ficar livre: %v", err)
	}
}

func TestTimer(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)

	timer, err := f.q.CreateTimeEntry(ctx, f.entry(f.user.ID, at(9, 0), time.Time{}))
	if err != nil {
		t.Fatal(err)
	}
	if timer.DurationMin != nil {
		t.Fatalf("timer aberto não tem duração, veio %d", *timer.DurationMin)
	}

	// Um segundo timer aberto da mesma pessoa é recusado. Como um timer aberto
	// vai até o infinito, a exclusão de sobreposição já pega o caso; o índice
	// único time_entries_one_open_timer é a segunda garantia e acelera GetOpenTimer.
	_, err = f.q.CreateTimeEntry(ctx, f.entry(f.user.ID, at(8, 0), time.Time{}))
	assertPgError(t, err, "23P01", "time_entries_no_overlap")

	// Enquanto o timer roda, nada pode ser lançado depois do início dele.
	_, err = f.q.CreateTimeEntry(ctx, f.entry(f.user.ID, at(11, 0), at(12, 0)))
	assertPgError(t, err, "23P01", "time_entries_no_overlap")

	open, err := f.q.GetOpenTimer(ctx, f.user.ID)
	if err != nil || open.ID != timer.ID {
		t.Fatalf("GetOpenTimer = %v, %v", open.ID, err)
	}

	stopped, err := f.q.StopTimer(ctx, db.StopTimerParams{ID: timer.ID, UserID: f.user.ID, EndedAt: at(9, 45)})
	if err != nil {
		t.Fatal(err)
	}
	if stopped.DurationMin == nil || *stopped.DurationMin != 45 {
		t.Fatalf("duração depois de parar = %v, quero 45", stopped.DurationMin)
	}
	if !stopped.UpdatedAt.After(timer.UpdatedAt) {
		t.Fatal("updated_at deveria avançar no UPDATE")
	}
	if _, err := f.q.GetOpenTimer(ctx, f.user.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("não deveria haver timer aberto: %v", err)
	}
}

func TestQueriesAreScopedToTheUser(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	e, err := f.q.CreateTimeEntry(ctx, f.entry(f.user.ID, at(9, 0), at(10, 0)))
	if err != nil {
		t.Fatal(err)
	}
	bia := createUser(t, f.q, f.org.ID, "bia@acme.com")

	if _, err := f.q.GetTimeEntry(ctx, db.GetTimeEntryParams{ID: e.ID, UserID: bia.ID}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("outra pessoa leu o lançamento: %v", err)
	}
	if n, _ := f.q.SoftDeleteTimeEntry(ctx, db.SoftDeleteTimeEntryParams{ID: e.ID, UserID: bia.ID}); n != 0 {
		t.Fatal("outra pessoa apagou o lançamento")
	}
	list, err := f.q.ListTimeEntriesInRange(ctx, db.ListTimeEntriesInRangeParams{UserID: bia.ID, RangeStart: day, RangeEnd: day.AddDate(0, 0, 1)})
	if err != nil || len(list) != 0 {
		t.Fatalf("lista da outra pessoa: %d itens, err=%v", len(list), err)
	}
}

func TestListTimeEntriesInRange(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	for _, r := range [][2]time.Time{
		{day.Add(-time.Hour), day.Add(30 * time.Minute)}, // começa no dia anterior e entra no dia
		{at(9, 0), at(10, 0)},
		{at(23, 30), day.Add(25 * time.Hour)},              // passa da meia-noite
		{day.Add(26 * time.Hour), day.Add(27 * time.Hour)}, // dia seguinte, fora
	} {
		if _, err := f.q.CreateTimeEntry(ctx, f.entry(f.user.ID, r[0], r[1])); err != nil {
			t.Fatal(err)
		}
	}
	list, err := f.q.ListTimeEntriesInRange(ctx, db.ListTimeEntriesInRangeParams{
		UserID: f.user.ID, RangeStart: day, RangeEnd: day.AddDate(0, 0, 1),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("esperava 3 lançamentos no dia, veio %d", len(list))
	}
	for i := 1; i < len(list); i++ {
		if list[i].StartedAt.Before(list[i-1].StartedAt) {
			t.Fatal("a lista deveria vir em ordem de início")
		}
	}
}

func TestUpsertJiraIssueKeepsTheNewestVersion(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	base := db.UpsertJiraIssueParams{
		OrganizationID: f.org.ID, JiraIssueID: f.issueID, Key: "TT-1", ProjectKey: "TT",
		ProjectName: "Timetrack", IssueType: "Task", StatusCategory: "done",
	}

	newer := base
	newer.Summary = "Título novo"
	newer.UpdatedAt = time.Now().Add(time.Hour)
	if n, err := f.q.UpsertJiraIssue(ctx, newer); err != nil || n != 1 {
		t.Fatalf("upsert mais novo: n=%d err=%v", n, err)
	}

	older := base
	older.Summary = "Título velho"
	older.UpdatedAt = time.Now().Add(-time.Hour)
	if n, err := f.q.UpsertJiraIssue(ctx, older); err != nil || n != 0 {
		t.Fatalf("upsert mais velho deveria ser ignorado: n=%d err=%v", n, err)
	}

	got, err := f.q.GetJiraIssueByKey(ctx, db.GetJiraIssueByKeyParams{OrganizationID: f.org.ID, Key: "TT-1"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Summary != "Título novo" {
		t.Fatalf("summary = %q, quero o mais novo", got.Summary)
	}
}

func TestUserEmailIsUniquePerOrganizationIgnoringCase(t *testing.T) {
	f := newFixture(t)
	_, err := f.q.CreateUser(context.Background(), db.CreateUserParams{
		OrganizationID: f.org.ID, Email: "ANA@acme.com", Name: "Ana", Timezone: "UTC", Role: "member",
	})
	assertPgError(t, err, "23505", "users_org_email_key")
}

func TestAuditLog(t *testing.T) {
	f := newFixture(t)
	err := f.q.InsertAuditLog(context.Background(), db.InsertAuditLogParams{
		OrganizationID: f.org.ID, ActorID: &f.user.ID, Entity: "activity", EntityID: f.activity.ID,
		Action: "create", Diff: []byte(`{"name":"Reunião interna"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
}

func assertPgError(t *testing.T, err error, code, constraint string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		t.Fatalf("esperava erro do Postgres %s (%s), veio %v", code, constraint, err)
	}
	if pgErr.Code != code || pgErr.ConstraintName != constraint {
		t.Fatalf("erro %s em %q, quero %s em %q: %s", pgErr.Code, pgErr.ConstraintName, code, constraint, pgErr.Message)
	}
}
