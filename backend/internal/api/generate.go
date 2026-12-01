// Package api contém o contrato HTTP gerado a partir de api/openapi.yaml
// e a implementação dos handlers.
package api

//go:generate go tool oapi-codegen -config oapi-codegen.yaml ../../../api/openapi.yaml
