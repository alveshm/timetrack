// Package testdb dá aos testes um PostgreSQL de verdade.
//
// Por padrão sobe um contêiner postgres:16-alpine com Testcontainers, um por
// pacote de teste. Para usar um Postgres que já está rodando (por exemplo o do
// `make db-up`), defina TEST_DATABASE_URL com um usuário que possa criar bancos.
//
// Cada teste recebe um banco próprio, clonado de um template já migrado, então
// os testes podem rodar em paralelo sem limpar dados uns dos outros.
//
// Sem Docker e sem TEST_DATABASE_URL os testes que usam o banco são pulados,
// exceto no CI (CI=true), onde falham.
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/alveshm/timetrack/backend/internal/database"
)

// Image é a mesma versão do Postgres do docker-compose.yml.
const Image = "postgres:16-alpine"

var (
	once      sync.Once
	server    *serverState
	serverErr error
)

type serverState struct {
	adminURL  string // banco "postgres" do servidor, para CREATE/DROP DATABASE
	template  string // nome do banco template já migrado
	container testcontainers.Container
}

// Main roda os testes do pacote e depois derruba o que este pacote criou.
// Use em TestMain: func TestMain(m *testing.M) { testdb.Main(m) }.
func Main(m *testing.M) {
	code := m.Run()
	if server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		server.close(ctx)
		cancel()
	}
	os.Exit(code)
}

// New devolve um pool para um banco novo, com todas as migrações aplicadas.
// O banco é apagado no fim do teste.
func New(t testing.TB) *pgxpool.Pool {
	t.Helper()
	s := start(t)
	return s.createDB(t, s.template)
}

// NewEmpty devolve um pool para um banco novo e vazio, sem migrações.
func NewEmpty(t testing.TB) *pgxpool.Pool {
	t.Helper()
	s := start(t)
	return s.createDB(t, "template0")
}

// Logger descarta os logs, para não poluir a saída dos testes.
func Logger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func start(t testing.TB) *serverState {
	t.Helper()
	once.Do(func() { server, serverErr = newServer() })
	if serverErr != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("Postgres de teste indisponível: %v", serverErr)
		}
		t.Skipf("Postgres de teste indisponível (precisa de Docker ou TEST_DATABASE_URL): %v", serverErr)
	}
	return server
}

func newServer() (s *serverState, err error) {
	// O Testcontainers entra em pânico (em vez de devolver erro) quando não acha
	// o Docker; vira erro aqui para o teste ser pulado ou falhar com uma mensagem clara.
	defer func() {
		if r := recover(); r != nil {
			s, err = nil, fmt.Errorf("docker indisponível: %v", r)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	s = &serverState{template: "timetrack_tpl_" + randomSuffix()}
	if u := os.Getenv("TEST_DATABASE_URL"); u != "" {
		s.adminURL = u
	} else {
		c, err := postgres.Run(ctx, Image,
			postgres.WithDatabase("postgres"),
			postgres.WithUsername("postgres"),
			postgres.WithPassword("postgres"),
			postgres.BasicWaitStrategies(),
		)
		if err != nil {
			return nil, err
		}
		s.container = c
		if s.adminURL, err = c.ConnectionString(ctx, "sslmode=disable"); err != nil {
			s.close(ctx)
			return nil, err
		}
	}

	if err := s.exec(ctx, "CREATE DATABASE "+pgx.Identifier{s.template}.Sanitize()); err != nil {
		s.close(ctx)
		return nil, err
	}
	pool, err := database.Open(ctx, s.urlFor(s.template))
	if err != nil {
		s.close(ctx)
		return nil, err
	}
	defer pool.Close()
	m, err := database.NewMigrator(pool, Logger())
	if err != nil {
		s.close(ctx)
		return nil, err
	}
	defer m.Close()
	if err := m.Up(ctx); err != nil {
		s.close(ctx)
		return nil, fmt.Errorf("migrar template: %w", err)
	}
	return s, nil
}

func (s *serverState) createDB(t testing.TB, template string) *pgxpool.Pool {
	t.Helper()
	ctx := context.Background()
	name := "timetrack_test_" + randomSuffix()
	err := s.exec(ctx, fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s",
		pgx.Identifier{name}.Sanitize(), pgx.Identifier{template}.Sanitize()))
	if err != nil {
		t.Fatalf("criar banco de teste: %v", err)
	}
	pool, err := database.Open(ctx, s.urlFor(name))
	if err != nil {
		t.Fatalf("abrir banco de teste: %v", err)
	}
	t.Cleanup(func() {
		pool.Close()
		if err := s.exec(context.Background(), "DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Logf("apagar banco de teste %s: %v", name, err)
		}
	})
	return pool
}

func (s *serverState) close(ctx context.Context) {
	if s.container != nil {
		_ = s.container.Terminate(ctx)
		return
	}
	// Com TEST_DATABASE_URL o servidor continua rodando: apaga só o template.
	_ = s.exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{s.template}.Sanitize()+" WITH (FORCE)")
}

func (s *serverState) exec(ctx context.Context, sql string) error {
	conn, err := pgx.Connect(ctx, s.adminURL)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)
	_, err = conn.Exec(ctx, sql)
	return err
}

// urlFor troca o banco da URL de administração.
func (s *serverState) urlFor(dbname string) string {
	u, err := url.Parse(s.adminURL)
	if err != nil {
		panic(err) // a URL já foi usada para conectar, então é válida
	}
	u.Path = "/" + dbname
	return u.String()
}

func randomSuffix() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
