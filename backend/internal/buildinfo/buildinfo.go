// Package buildinfo guarda a versão e o commit gravados no binário via -ldflags.
package buildinfo

// Preenchidos no build com:
//
//	-ldflags "-X github.com/alveshm/timetrack/backend/internal/buildinfo.Version=0.1.0 -X ...Commit=abc123"
var (
	Version = "dev"
	Commit  = "none"
)
