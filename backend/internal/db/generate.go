// Package db tem as queries tipadas geradas pelo sqlc a partir de
// internal/db/queries/*.sql, com o schema lido das migrações em
// internal/database/migrations.
//
// Não edite os arquivos *.gen.go: mude o SQL e rode `make generate`.
// O sqlc compila com cgo, então a geração precisa de um compilador C (gcc ou clang).
package db

//go:generate go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.30.0 generate -f ../../sqlc.yaml
