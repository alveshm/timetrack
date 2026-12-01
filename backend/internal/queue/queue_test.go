package queue_test

import (
	"context"
	"testing"
	"time"

	"github.com/riverqueue/river"

	"github.com/alveshm/timetrack/backend/internal/queue"
	"github.com/alveshm/timetrack/backend/internal/testdb"
)

func TestMain(m *testing.M) { testdb.Main(m) }

// A API enfileira com o cliente de inserção e o worker executa.
func TestWorkerRunsJobsInsertedByTheAPI(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool := testdb.New(t)

	worker, err := queue.NewWorkerClient(pool, queue.Config{
		Logger: testdb.Logger(),
		// Longe o bastante para só o heartbeat da subida (RunOnStart) rodar.
		HeartbeatInterval: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	events, unsubscribe := worker.Subscribe(river.EventKindJobCompleted, river.EventKindJobFailed)
	defer unsubscribe()

	if err := worker.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = worker.Stop(stopCtx)
	})

	// O heartbeat periódico roda assim que o worker sobe.
	waitCompleted(ctx, t, events, "heartbeat")

	api, err := queue.NewInsertClient(pool, testdb.Logger())
	if err != nil {
		t.Fatal(err)
	}
	// Enfileira dentro de uma transação, como a API fará junto com os dados.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	res, err := api.InsertTx(ctx, tx, queue.HeartbeatArgs{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	ev := waitCompleted(ctx, t, events, "heartbeat")
	if ev.Job.ID != res.Job.ID {
		t.Fatalf("completou o job %d, esperava o %d", ev.Job.ID, res.Job.ID)
	}
}

// Um job enfileirado numa transação desfeita não existe.
func TestRolledBackInsertIsNotQueued(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)
	api, err := queue.NewInsertClient(pool, testdb.Logger())
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := api.InsertTx(ctx, tx, queue.HeartbeatArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM river_job").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("river_job tem %d jobs, quero 0", n)
	}
}

func waitCompleted(ctx context.Context, t *testing.T, events <-chan *river.Event, kind string) *river.Event {
	t.Helper()
	for {
		select {
		case ev := <-events:
			if ev.Kind == river.EventKindJobFailed {
				t.Fatalf("job %s falhou: %v", ev.Job.Kind, ev.Job.Errors)
			}
			if ev.Job.Kind == kind {
				return ev
			}
		case <-ctx.Done():
			t.Fatalf("o job %s não completou a tempo", kind)
		}
	}
}
