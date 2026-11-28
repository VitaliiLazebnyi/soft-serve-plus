package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"charm.land/log/v2"
)

// trace logs a query at debug level. Only the number of arguments is logged,
// never their values: they include webhook secrets and URLs, password and
// token hashes, and delivery payloads.
func trace(l *log.Logger, query string, args ...interface{}) {
	if l != nil {
		// Collapse newlines, tabs and runs of spaces into single spaces.
		query = strings.Join(strings.Fields(query), " ")
		l.Debug("trace", "query", query, "args", len(args))
	}
}

// mapError maps err with WrapError. A mapped constraint violation reads as
// the generic message of the error it maps to, so the driver error, which
// names the constraint that failed, is logged here at debug level. l is the
// handler's error logger, which unlike the query trace is set outside verbose
// mode too; a nil l skips the log.
func mapError(l *log.Logger, err error) error {
	err = WrapError(err)
	var me *mappedError
	if l != nil && errors.As(err, &me) {
		l.Debug("constraint violation", "err", me.driver)
	}
	return err
}

// writingQuery matches a statement that writes: one that starts with INSERT,
// UPDATE, DELETE or REPLACE, or has a RETURNING clause or a data-changing
// statement in a WITH. A read that merely contains one of these as text, as
// in a string, matches too, and then only takes a turn it did not need.
var writingQuery = regexp.MustCompile(`(?is)^\s*(insert|update|delete|replace)\b|\b(insert|update|delete|returning)\b`)

// writeTurn takes, on SQLite, the turn of a statement that writes when
// write is set, so it queues with the write transactions (see DB); the
// returned function gives the turn up.
func (d *DB) writeTurn(ctx context.Context, write bool) (func(), error) {
	if !write {
		return func() {}, nil
	}
	release, err := d.takeWriteTurn(ctx)
	if err != nil {
		return nil, fmt.Errorf("wait for the write turn: %w", err)
	}
	return release, nil
}

// SelectContext wraps sqlx.SelectContext: it logs the query and the
// number of its arguments, and maps the error with WrapError. On SQLite a
// query that writes takes the write turn (see DB).
func (d *DB) SelectContext(ctx context.Context, dest interface{}, query string, args ...interface{}) error {
	release, err := d.writeTurn(ctx, d.writeSlot != nil && writingQuery.MatchString(query))
	if err != nil {
		return err
	}
	defer release()
	trace(d.logger, query, args...)
	return mapError(d.errLog, d.x.SelectContext(ctx, dest, query, args...))
}

// GetContext wraps sqlx.GetContext: it logs the query and the
// number of its arguments, and maps the error with WrapError. On SQLite a
// query that writes, such as an INSERT with RETURNING, takes the write turn
// (see DB).
func (d *DB) GetContext(ctx context.Context, dest interface{}, query string, args ...interface{}) error {
	release, err := d.writeTurn(ctx, d.writeSlot != nil && writingQuery.MatchString(query))
	if err != nil {
		return err
	}
	defer release()
	trace(d.logger, query, args...)
	return mapError(d.errLog, d.x.GetContext(ctx, dest, query, args...))
}

// ExecContext wraps sqlx.ExecContext: it logs the query and the
// number of its arguments, and maps the error with WrapError. On SQLite it
// takes the write turn (see DB).
func (d *DB) ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	release, err := d.writeTurn(ctx, d.writeSlot != nil)
	if err != nil {
		return nil, err
	}
	defer release()
	trace(d.logger, query, args...)
	res, err := d.x.ExecContext(ctx, query, args...)
	return res, mapError(d.errLog, err)
}

// SelectContext wraps sqlx.SelectContext: it logs the query and the
// number of its arguments, and maps the error with WrapError.
func (t *Tx) SelectContext(ctx context.Context, dest interface{}, query string, args ...interface{}) error {
	trace(t.logger, query, args...)
	return mapError(t.errLog, t.x.SelectContext(ctx, dest, query, args...))
}

// GetContext wraps sqlx.GetContext: it logs the query and the
// number of its arguments, and maps the error with WrapError.
func (t *Tx) GetContext(ctx context.Context, dest interface{}, query string, args ...interface{}) error {
	trace(t.logger, query, args...)
	return mapError(t.errLog, t.x.GetContext(ctx, dest, query, args...))
}

// ExecContext wraps sqlx.ExecContext: it logs the query and the
// number of its arguments, and maps the error with WrapError.
func (t *Tx) ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	trace(t.logger, query, args...)
	res, err := t.x.ExecContext(ctx, query, args...)
	return res, mapError(t.errLog, err)
}
