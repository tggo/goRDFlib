package sqlitestore

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// migrateNamespaces upgrades a database file created by an older version, whose
// namespaces table declared `namespace TEXT NOT NULL UNIQUE`. That constraint
// let a namespace carry only one prefix: binding a second one silently deleted
// the first. SQLite cannot drop a column constraint in place, so the table is
// rebuilt in one transaction, keeping every binding and its bind order (rows are
// copied in rowid order, which Prefix uses to pick the latest prefix).
//
// Safe to call on every open: a table without the constraint is left alone. The
// write lock is taken first (BEGIN IMMEDIATE) and the check repeated under it,
// so two processes opening the same old file do not both rebuild it.
func migrateNamespaces(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("sqlitestore: migrate namespaces: %w", err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return fmt.Errorf("sqlitestore: migrate namespaces: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			conn.ExecContext(context.WithoutCancel(ctx), "ROLLBACK")
		}
	}()

	var ddl string
	err = conn.QueryRowContext(ctx,
		"SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'namespaces'").Scan(&ddl)
	if err != nil {
		return fmt.Errorf("sqlitestore: migrate namespaces: %w", err)
	}
	if strings.Contains(strings.ToUpper(ddl), "UNIQUE") {
		for _, q := range []string{
			`CREATE TABLE namespaces_new (prefix TEXT PRIMARY KEY, namespace TEXT NOT NULL)`,
			`INSERT INTO namespaces_new (prefix, namespace) SELECT prefix, namespace FROM namespaces ORDER BY rowid`,
			`DROP TABLE namespaces`,
			`ALTER TABLE namespaces_new RENAME TO namespaces`,
		} {
			if _, err := conn.ExecContext(ctx, q); err != nil {
				return fmt.Errorf("sqlitestore: migrate namespaces (drop UNIQUE on namespace): %w", err)
			}
		}
	}
	if _, err := conn.ExecContext(ctx,
		`CREATE INDEX IF NOT EXISTS idx_namespaces_ns ON namespaces(namespace)`); err != nil {
		return fmt.Errorf("sqlitestore: migrate namespaces: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "COMMIT"); err != nil {
		return fmt.Errorf("sqlitestore: migrate namespaces: %w", err)
	}
	committed = true
	return nil
}
