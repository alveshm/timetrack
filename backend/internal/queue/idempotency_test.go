package queue_test

import (
	"context"
	"testing"

	"github.com/riverqueue/river"

	"github.com/alveshm/timetrack/backend/internal/db"
	"github.com/alveshm/timetrack/backend/internal/queue"
	"github.com/alveshm/timetrack/backend/internal/testdb"
)

func TestCleanupIdempotencyKeysDeletesOnlyExpired(t *testing.T) {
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
	for _, k := range []string{"velha", "nova"} {
		if err := q.SaveIdempotencyKey(ctx, db.SaveIdempotencyKeyParams{
			UserID: u.ID, Key: k, Operation: "POST /x", RequestHash: []byte{1}, StatusCode: 201, Response: []byte(`{}`),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, "UPDATE idempotency_keys SET created_at = now() - interval '25 hours' WHERE key = 'velha'"); err != nil {
		t.Fatal(err)
	}

	w := &queue.CleanupIdempotencyKeysWorker{DB: pool, Logger: testdb.Logger()}
	if err := w.Work(ctx, &river.Job[queue.CleanupIdempotencyKeysArgs]{}); err != nil {
		t.Fatal(err)
	}
	var keys []string
	rows, _ := pool.Query(ctx, "SELECT key FROM idempotency_keys")
	for rows.Next() {
		var k string
		_ = rows.Scan(&k)
		keys = append(keys, k)
	}
	if rows.Err() != nil || len(keys) != 1 || keys[0] != "nova" {
		t.Fatalf("sobraram %v (err %v), esperava só [nova]", keys, rows.Err())
	}
}
