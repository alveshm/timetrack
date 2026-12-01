package queue_test

import (
	"context"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/queue"
	"github.com/alveshm/timetrack/backend/internal/testdb"
)

func TestCleanupSessionsDeletesOnlyExpired(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	q := db.New(pool)
	org, err := q.CreateOrganization(ctx, db.CreateOrganizationParams{Name: "Empresa", DefaultTimezone: "America/Sao_Paulo"})
	if err != nil {
		t.Fatal(err)
	}
	u, err := q.CreateUser(ctx, db.CreateUserParams{OrganizationID: org.ID, Email: "a@b.c", Name: "A", Timezone: "UTC", Role: "member"})
	if err != nil {
		t.Fatal(err)
	}
	for i, exp := range []time.Time{time.Now().Add(-time.Minute), time.Now().Add(time.Hour)} {
		if _, err := q.CreateSession(ctx, db.CreateSessionParams{
			TokenHash: []byte{byte(i)}, UserID: u.ID, CsrfToken: "c", ExpiresAt: exp,
		}); err != nil {
			t.Fatal(err)
		}
		if err := q.CreateLoginRequest(ctx, db.CreateLoginRequestParams{
			State: string(rune('a' + i)), Nonce: "n", CodeVerifier: "v", ReturnTo: "/", ExpiresAt: exp,
		}); err != nil {
			t.Fatal(err)
		}
	}

	w := &queue.CleanupSessionsWorker{DB: pool, Logger: testdb.Logger()}
	if err := w.Work(ctx, &river.Job[queue.CleanupSessionsArgs]{}); err != nil {
		t.Fatal(err)
	}
	var sessions, logins int
	if err := pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM sessions), (SELECT count(*) FROM login_requests)").Scan(&sessions, &logins); err != nil {
		t.Fatal(err)
	}
	if sessions != 1 || logins != 1 {
		t.Fatalf("sobraram %d sessões e %d pedidos de login, esperava 1 e 1", sessions, logins)
	}
}
