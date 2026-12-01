package database_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alveshm/timetrack/backend/internal/database"
	"github.com/alveshm/timetrack/backend/internal/testdb"
)

func TestMain(m *testing.M) { testdb.Main(m) }

// As migrações precisam subir, descer uma a uma e subir de novo num banco vazio.
func TestMigrationsUpDownUp(t *testing.T) {
	ctx := context.Background()
	pool := testdb.NewEmpty(t)
	m := newMigrator(t, pool)

	if err := database.RequireMigrated(ctx, pool, testdb.Logger()); !errors.Is(err, database.ErrPendingMigrations) {
		t.Fatalf("banco vazio: RequireMigrated = %v, quero ErrPendingMigrations", err)
	}

	if err := m.Up(ctx); err != nil {
		t.Fatalf("up: %v", err)
	}
	assertTables(t, pool, true)
	if err := database.RequireMigrated(ctx, pool, testdb.Logger()); err != nil {
		t.Fatalf("depois do up: RequireMigrated = %v", err)
	}
	// Rodar de novo não faz nada.
	if err := m.Up(ctx); err != nil {
		t.Fatalf("segundo up: %v", err)
	}

	// Desce uma migração por vez até não sobrar nenhuma do Timetrack.
	status, err := m.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for range status {
		if err := m.Down(ctx); err != nil {
			t.Fatalf("down: %v", err)
		}
	}
	assertTables(t, pool, false)
	if !tableExists(t, pool, "river_job") {
		t.Fatal("down não deveria remover as tabelas do River")
	}
	// Sem nada para desfazer, down não falha.
	if err := m.Down(ctx); err != nil {
		t.Fatalf("down sem migrações: %v", err)
	}

	if err := m.Reset(ctx); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if tableExists(t, pool, "river_job") {
		t.Fatal("reset deveria remover as tabelas do River")
	}

	if err := m.Up(ctx); err != nil {
		t.Fatalf("up depois do reset: %v", err)
	}
	assertTables(t, pool, true)
}

func TestStatusListsEveryMigration(t *testing.T) {
	ctx := context.Background()
	m := newMigrator(t, testdb.New(t))
	status, err := m.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(status) < 2 {
		t.Fatalf("esperava ao menos 2 migrações, veio %d", len(status))
	}
	for _, s := range status {
		if !s.Applied {
			t.Errorf("%s deveria estar aplicada", s.File)
		}
	}
}

func TestUUIDv7(t *testing.T) {
	ctx := context.Background()
	pool := testdb.New(t)

	var ids []uuid.UUID
	for range 50 {
		var id uuid.UUID
		if err := pool.QueryRow(ctx, "SELECT uuid_generate_v7()").Scan(&id); err != nil {
			t.Fatal(err)
		}
		if id.Version() != 7 || id.Variant() != uuid.RFC4122 {
			t.Fatalf("%s: versão %d, variante %v", id, id.Version(), id.Variant())
		}
		ids = append(ids, id)
	}
	// Os 48 primeiros bits são o horário, então a ordem não pode voltar no tempo.
	for i := 1; i < len(ids); i++ {
		if ids[i].Time() < ids[i-1].Time() {
			t.Fatalf("UUID %d voltou no tempo: %s antes de %s", i, ids[i], ids[i-1])
		}
	}
}

var baseTables = []string{
	"organizations", "users", "teams", "team_members", "activities",
	"jira_issues", "time_entries", "audit_log",
}

func assertTables(t *testing.T, pool *pgxpool.Pool, want bool) {
	t.Helper()
	for _, name := range baseTables {
		if got := tableExists(t, pool, name); got != want {
			t.Errorf("tabela %s existe = %v, quero %v", name, got, want)
		}
	}
}

func tableExists(t *testing.T, pool *pgxpool.Pool, name string) bool {
	t.Helper()
	var ok bool
	err := pool.QueryRow(context.Background(), "SELECT to_regclass($1) IS NOT NULL", "public."+name).Scan(&ok)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func newMigrator(t *testing.T, pool *pgxpool.Pool) *database.Migrator {
	t.Helper()
	m, err := database.NewMigrator(pool, testdb.Logger())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m
}
