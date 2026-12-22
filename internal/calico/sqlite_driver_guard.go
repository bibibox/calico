package calico

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"sync"
)

// openGuardedSQLiteDB opens a modernc.org/sqlite handle through a thin
// database/sql/driver wrapper that works around modernc.org/sqlite v1.34.5's
// (*stmt).query context-cancellation leak: when ctx cancels after sqlite3_step
// returns SQLITE_ROW and newRows takes ownership of pstmt (setting pstmt=0),
// the driver's defer overwrites r=nil without calling r.Close(). That leaks an
// active SELECT statement on the SQLite connection permanently, leaving the
// B-tree in TRANS_READ so:
//   - every PRAGMA wal_checkpoint fails with SQLITE_LOCKED (6);
//   - the leaked read cursor pins herd.db-wal indefinitely (unbounded growth);
//   - any commit from another connection turns every subsequent write on the
//     poisoned handle (even BEGIN IMMEDIATE) into SQLITE_BUSY_SNAPSHOT (517)
//     until the process restarts.
//
// Passing context.Background() to the underlying QueryContext / StmtQueryContext
// prevents modernc's interruptOnDone race on row-returning statements while
// honoring ctx.Err() immediately before and after (explicitly closing rows when
// canceled).
var (
	baseSQLiteDriverOnce sync.Once
	baseSQLiteDriver     driver.Driver
	baseSQLiteDriverErr  error
)

func getBaseSQLiteDriver() (driver.Driver, error) {
	baseSQLiteDriverOnce.Do(func() {
		db, err := sql.Open("sqlite", "")
		if err != nil {
			baseSQLiteDriverErr = err
			return
		}
		baseSQLiteDriver = db.Driver()
		_ = db.Close()
	})
	return baseSQLiteDriver, baseSQLiteDriverErr
}

func openGuardedSQLiteDB(dsn string) (*sql.DB, error) {
	base, err := getBaseSQLiteDriver()
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(&guardedSQLiteConnector{base: base, dsn: dsn}), nil
}

type guardedSQLiteConnector struct {
	base driver.Driver
	dsn  string
}

func (c *guardedSQLiteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := c.base.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &guardedSQLiteConn{raw: raw}, nil
}

func (c *guardedSQLiteConnector) Driver() driver.Driver {
	return guardedSQLiteDriver{base: c.base}
}

type guardedSQLiteDriver struct {
	base driver.Driver
}

func (d guardedSQLiteDriver) Open(name string) (driver.Conn, error) {
	raw, err := d.base.Open(name)
	if err != nil {
		return nil, err
	}
	return &guardedSQLiteConn{raw: raw}, nil
}

type guardedSQLiteConn struct {
	raw driver.Conn
}

func (c *guardedSQLiteConn) Prepare(query string) (driver.Stmt, error) {
	s, err := c.raw.Prepare(query)
	if err != nil {
		return nil, err
	}
	return &guardedSQLiteStmt{raw: s}, nil
}

func (c *guardedSQLiteConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if pc, ok := c.raw.(driver.ConnPrepareContext); ok {
		s, err := pc.PrepareContext(ctx, query)
		if err != nil {
			return nil, err
		}
		return &guardedSQLiteStmt{raw: s}, nil
	}
	return c.Prepare(query)
}

func (c *guardedSQLiteConn) Close() error { return c.raw.Close() }

func (c *guardedSQLiteConn) Begin() (driver.Tx, error) { return c.raw.Begin() }

func (c *guardedSQLiteConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if bt, ok := c.raw.(driver.ConnBeginTx); ok {
		return bt.BeginTx(ctx, opts)
	}
	return c.raw.Begin()
}

func (c *guardedSQLiteConn) Ping(ctx context.Context) error {
	if p, ok := c.raw.(driver.Pinger); ok {
		return p.Ping(ctx)
	}
	return nil
}

func (c *guardedSQLiteConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if ec, ok := c.raw.(driver.ExecerContext); ok {
		return ec.ExecContext(ctx, query, args)
	}
	return nil, driver.ErrSkip
}

func (c *guardedSQLiteConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	qc, ok := c.raw.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	rows, err := qc.QueryContext(context.Background(), query, args)
	if err != nil {
		return nil, err
	}
	if cerr := ctx.Err(); cerr != nil {
		_ = rows.Close()
		return nil, cerr
	}
	return rows, nil
}

func (c *guardedSQLiteConn) ResetSession(ctx context.Context) error {
	if sr, ok := c.raw.(driver.SessionResetter); ok {
		return sr.ResetSession(ctx)
	}
	return nil
}

func (c *guardedSQLiteConn) IsValid() bool {
	if v, ok := c.raw.(driver.Validator); ok {
		return v.IsValid()
	}
	return true
}

type guardedSQLiteStmt struct {
	raw driver.Stmt
}

func (s *guardedSQLiteStmt) Close() error  { return s.raw.Close() }
func (s *guardedSQLiteStmt) NumInput() int { return s.raw.NumInput() }

func (s *guardedSQLiteStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.raw.Exec(args)
}

func (s *guardedSQLiteStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if ec, ok := s.raw.(driver.StmtExecContext); ok {
		return ec.ExecContext(ctx, args)
	}
	return nil, driver.ErrSkip
}

func (s *guardedSQLiteStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.raw.Query(args)
}

func (s *guardedSQLiteStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	qc, ok := s.raw.(driver.StmtQueryContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	rows, err := qc.QueryContext(context.Background(), args)
	if err != nil {
		return nil, err
	}
	if cerr := ctx.Err(); cerr != nil {
		_ = rows.Close()
		return nil, cerr
	}
	return rows, nil
}

func isSQLiteLockedErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "SQLITE_LOCKED") ||
		strings.Contains(msg, "database table is locked") ||
		strings.Contains(msg, "(6)")
}

func discardPoisonedSQLiteConn(db *sql.DB) {
	if db == nil {
		return
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		return
	}
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
}
