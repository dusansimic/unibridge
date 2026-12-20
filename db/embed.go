// SPDX-License-Identifier: BSD-2-Clause

// Package db embeds the goose SQL migrations.
package db

import "embed"

// SQLiteMigrations holds the SQLite goose migrations under migrations/sqlite.
//
//go:embed migrations/sqlite/*.sql
var SQLiteMigrations embed.FS
