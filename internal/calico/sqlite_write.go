package calico

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"time"
)

const sqliteCommitWait = 250 * time.Millisecond

// sqliteWriteConn uses the same connection and deadline for every statement.
type sqliteWriteConn struct {
	ctx  context.Context
	conn *sql.Conn
}

func sqliteBusyTimeout(timeout int) string {
	return fmt.Sprintf("PRAGMA busy_timeout=%d", timeout)
}

func (c sqliteWriteConn) Exec(query string, args ...any) (sql.Result, error) {
	return c.conn.ExecContext(c.ctx, query, args...)
}

func (c sqliteWriteConn) QueryRow(query string, args ...any) *sql.Row {
	return c.conn.QueryRowContext(c.ctx, query, args...)
}

func (c sqliteWriteConn) Query(query string, args ...any) (*sql.Rows, error) {
	return c.conn.QueryContext(c.ctx, query, args...)
}

// withSQLiteWrite reserves the SQLite writer before reading or changing rows.
// The callback can request a rollback for an idempotent no-op.
func withSQLiteWrite(ctx context.Context, db *sql.DB, timeout time.Duration, write func(sqlExecer) (bool, error)) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Close()
	tx := sqliteWriteConn{ctx: ctx, conn: conn}
	// SQLite's busy handler may continue sleeping after context cancellation.
	// Fit its wait inside the budget and restore the pool's setting on return.
	var originalBusyTimeout int
	if err := tx.QueryRow(`PRAGMA busy_timeout`).Scan(&originalBusyTimeout); err != nil {
		return false, err
	}
	deadline, _ := ctx.Deadline() // WithTimeout guarantees a deadline.
	beginBudget := time.Until(deadline) - sqliteCommitWait
	if beginBudget <= 0 {
		return false, context.DeadlineExceeded
	}
	controlCtx := context.Background()
	discardConn := func() { _ = conn.Raw(func(any) error { return driver.ErrBadConn }) }
	rollback := false
	defer func() {
		// Finish cleanup even when the receipt's context has expired.
		if rollback {
			if _, err := conn.ExecContext(controlCtx, "ROLLBACK"); err != nil {
				discardConn()
				return
			}
		}
		if _, err := conn.ExecContext(controlCtx, sqliteBusyTimeout(originalBusyTimeout)); err != nil {
			discardConn()
		}
	}()
	busyTimeout := min(originalBusyTimeout, int(beginBudget.Milliseconds()))
	if _, err := tx.Exec(sqliteBusyTimeout(busyTimeout)); err != nil {
		return false, err
	}
	if _, err := tx.Exec("BEGIN IMMEDIATE"); err != nil {
		if ctx.Err() != nil {
			// Cancellation may race with SQLite opening the transaction.
			discardConn()
		}
		return false, fmt.Errorf("begin SQLite write: %w", err)
	}
	rollback = true

	commit, err := write(tx)
	if err != nil || !commit {
		return false, err
	}
	// Cap the final lock wait and check the deadline before committing. Using
	// the cancellable context for COMMIT would let the driver report a
	// cancellation racing with a successful commit, hiding the write from
	// the live state until restart.
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return false, context.DeadlineExceeded
	}
	commitWait := min(busyTimeout, int(min(remaining, sqliteCommitWait).Milliseconds()))
	if _, err := tx.Exec(sqliteBusyTimeout(commitWait)); err != nil {
		return false, err
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if _, err := conn.ExecContext(controlCtx, "COMMIT"); err != nil {
		// SQLite may leave the transaction open. The deferred rollback
		// finishes it before the connection returns to the pool.
		return false, fmt.Errorf("commit: %w", err)
	}
	rollback = false
	return true, nil
}

func execOneChangedRow(tx sqlExecer, query string, args ...any) error {
	return expectOneChangedRow(tx.Exec(query, args...))
}

func expectOneChangedRow(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("expected one changed row, got %d", n)
	}
	return nil
}
