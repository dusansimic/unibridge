// SPDX-License-Identifier: BSD-2-Clause

package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/dusansimic/unibridge/internal/store"
)

func cmdDBBackup(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("db backup")
	path := fs.String("config", "", "path to the config file")
	out := fs.String("out", "", "backup file to create (must not exist)")
	cfg, err := loadConfig(fs, path, args)
	if err != nil {
		return err
	}
	if *out == "" {
		return errors.New("--out is required")
	}
	st, err := store.OpenSQLite(ctx, cfg.Database.Path)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer func() { _ = st.Close() }()
	if err := st.Backup(ctx, *out); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "backup written to %s\n", *out)
	return nil
}

func cmdDBMigrate(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("db migrate")
	path := fs.String("config", "", "path to the config file")
	cfg, err := loadConfig(fs, path, args)
	if err != nil {
		return err
	}
	st, err := store.OpenSQLite(ctx, cfg.Database.Path) // runs migrations
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	if err := st.Close(); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "database %s is up to date\n", cfg.Database.Path)
	return nil
}
