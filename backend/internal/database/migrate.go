package database

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"

	"github.com/alveshm/timetrack/backend/internal/logx"
)

// Migrations são os arquivos SQL das tabelas do Timetrack, no formato do goose
// (https://pressly.github.io/goose/). Também são a fonte do schema para o sqlc.
//
//go:embed migrations/*.sql
var migrations embed.FS

// MigrationsFS devolve os arquivos de migração, com os nomes na raiz.
func MigrationsFS() fs.FS {
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		panic(err) // só falha se o diretório embutido sumir, o que o compilador impede
	}
	return sub
}

// Migrator aplica as migrações do Timetrack (goose) e as tabelas da fila River.
//
// As duas trilhas têm versões separadas: goose_db_version para as nossas e
// river_migration para as do River. Assim, atualizar o River não exige copiar
// SQL da biblioteca para o repositório.
type Migrator struct {
	db     *sql.DB
	goose  *goose.Provider
	river  *rivermigrate.Migrator[pgx.Tx]
	logger *slog.Logger
}

// NewMigrator prepara as migrações sobre o pool. Feche com Close.
func NewMigrator(pool *pgxpool.Pool, logger *slog.Logger) (*Migrator, error) {
	db := stdlib.OpenDBFromPool(pool)
	// O lock consultivo impede que duas instâncias apliquem migrações ao mesmo tempo.
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, MigrationsFS(), goose.WithSessionLocker(locker))
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("carregar migrações: %w", err)
	}
	river, err := rivermigrate.New(riverpgxv5.New(pool), &rivermigrate.Config{Logger: logx.AtLeast(logger, slog.LevelWarn)})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("carregar migrações do River: %w", err)
	}
	return &Migrator{db: db, goose: provider, river: river, logger: logger}, nil
}

// Close libera a conexão usada pelo goose. O pool continua aberto.
func (m *Migrator) Close() error { return m.db.Close() }

// Up aplica tudo que falta: primeiro o River, depois as nossas migrações.
func (m *Migrator) Up(ctx context.Context) error {
	res, err := m.river.Migrate(ctx, rivermigrate.DirectionUp, nil)
	if err != nil {
		return fmt.Errorf("river: %w", err)
	}
	for _, v := range res.Versions {
		m.logger.Info("migração aplicada", "trilha", "river", "versao", v.Version)
	}

	results, err := m.goose.Up(ctx)
	for _, r := range results {
		m.logger.Info("migração aplicada", "trilha", "timetrack", "arquivo", r.Source.Path, "duracao", r.Duration)
	}
	if err != nil {
		return fmt.Errorf("timetrack: %w", err)
	}
	return nil
}

// Down desfaz a última migração do Timetrack. As tabelas do River ficam.
func (m *Migrator) Down(ctx context.Context) error {
	r, err := m.goose.Down(ctx)
	if errors.Is(err, goose.ErrNoNextVersion) {
		m.logger.Info("nenhuma migração para desfazer")
		return nil
	}
	if err != nil {
		return fmt.Errorf("timetrack: %w", err)
	}
	m.logger.Info("migração desfeita", "trilha", "timetrack", "arquivo", r.Source.Path)
	return nil
}

// Reset desfaz todas as migrações, inclusive as do River, e deixa o banco vazio.
func (m *Migrator) Reset(ctx context.Context) error {
	results, err := m.goose.DownTo(ctx, 0)
	for _, r := range results {
		m.logger.Info("migração desfeita", "trilha", "timetrack", "arquivo", r.Source.Path)
	}
	if err != nil {
		return fmt.Errorf("timetrack: %w", err)
	}
	res, err := m.river.Migrate(ctx, rivermigrate.DirectionDown, &rivermigrate.MigrateOpts{TargetVersion: -1})
	if err != nil {
		return fmt.Errorf("river: %w", err)
	}
	for _, v := range res.Versions {
		m.logger.Info("migração desfeita", "trilha", "river", "versao", v.Version)
	}
	return nil
}

// Status é o estado de uma migração do Timetrack.
type Status struct {
	Version int64
	File    string
	Applied bool
}

// Status lista as migrações do Timetrack e diz quais já foram aplicadas.
func (m *Migrator) Status(ctx context.Context) ([]Status, error) {
	list, err := m.goose.Status(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Status, 0, len(list))
	for _, s := range list {
		out = append(out, Status{
			Version: s.Source.Version,
			File:    s.Source.Path,
			Applied: s.State == goose.StateApplied,
		})
	}
	return out, nil
}

// Pending diz se falta aplicar alguma migração do Timetrack ou do River.
func (m *Migrator) Pending(ctx context.Context) (bool, error) {
	has, err := m.goose.HasPending(ctx)
	if err != nil || has {
		return has, err
	}
	res, err := m.river.Migrate(ctx, rivermigrate.DirectionUp, &rivermigrate.MigrateOpts{DryRun: true})
	if err != nil {
		return false, err
	}
	return len(res.Versions) > 0, nil
}

// ErrPendingMigrations indica que o banco está atrás do código.
var ErrPendingMigrations = errors.New("há migrações pendentes: rode `make migrate`")

// RequireMigrated falha com ErrPendingMigrations se faltar aplicar alguma
// migração. A API e o worker chamam na subida para não rodar contra um schema velho.
func RequireMigrated(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) error {
	m, err := NewMigrator(pool, logger)
	if err != nil {
		return err
	}
	defer m.Close()
	pending, err := m.Pending(ctx)
	if err != nil {
		return fmt.Errorf("conferir migrações: %w", err)
	}
	if pending {
		return ErrPendingMigrations
	}
	return nil
}
