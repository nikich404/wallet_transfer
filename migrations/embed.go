// Package migrations embeds the SQL migrations so the server binary is self-contained.
package migrations

import "embed"

// FS holds the goose migration files.
//
//go:embed *.sql
var FS embed.FS
