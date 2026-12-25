package testutil

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"testing"
)

type FakeQuery struct {
	Columns  []string
	Rows     [][]driver.Value
	QueryErr error
	RowsErr  error
	Args     []driver.Value
}

func NewFakeDB(tb testing.TB, q *FakeQuery) *sql.DB {
	tb.Helper()
	db := sql.OpenDB(fakeConnector{q})
	tb.Cleanup(func() {
		if err := db.Close(); err != nil {
			tb.Errorf("closing fake db: %v", err)
		}
	})
	return db
}

type fakeConnector struct{ q *FakeQuery }

func (c fakeConnector) Connect(context.Context) (driver.Conn, error) { return fakeConn(c), nil }
func (c fakeConnector) Driver() driver.Driver                        { return nil }

type fakeConn struct{ q *FakeQuery }

func (fakeConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not supported") }
func (fakeConn) Begin() (driver.Tx, error)           { return nil, errors.New("not supported") }
func (fakeConn) Close() error                        { return nil }

func (c fakeConn) QueryContext(_ context.Context, _ string, args []driver.NamedValue) (driver.Rows, error) {
	for _, a := range args {
		c.q.Args = append(c.q.Args, a.Value)
	}
	if c.q.QueryErr != nil {
		return nil, c.q.QueryErr
	}
	return &fakeRows{q: c.q}, nil
}

type fakeRows struct {
	q    *FakeQuery
	next int
}

func (r *fakeRows) Columns() []string { return r.q.Columns }
func (r *fakeRows) Close() error      { return nil }

func (r *fakeRows) Next(dest []driver.Value) error {
	if r.next == len(r.q.Rows) {
		if r.q.RowsErr != nil {
			return r.q.RowsErr
		}
		return io.EOF
	}
	copy(dest, r.q.Rows[r.next])
	r.next++
	return nil
}
