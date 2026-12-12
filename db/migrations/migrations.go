// Package migrations embeds the SQL migration files into the binary.
//
// Migrations are forward-only: never edit a file once it has been merged.
// To change the schema, add a new numbered file.
package migrations

import "embed"

// FS holds every migration file in this directory.
//
//go:embed *.sql
var FS embed.FS
