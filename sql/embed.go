// Package sqlfiles embeds the goose migrations so binaries and tests can
// apply them without reading the source tree.
package sqlfiles

import "embed"

// Migrations holds sql/migrations/*.sql under the "migrations" directory.
//
//go:embed migrations/*.sql
var Migrations embed.FS
