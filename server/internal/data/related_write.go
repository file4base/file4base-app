package data

import (
	"context"
	"errors"
	"fmt"

	"github.com/file4base/file4base-app/server/internal/dbal"
)

// ErrFirstRelatedChanged is returned by UpdateFirstRelatedAlong when the first
// record at the end of the path is not the one the caller read: another
// record is there now, and nothing is written.
var ErrFirstRelatedChanged = errors.New("the related record changed since it was read")

// ErrPathEndExternal is returned when the last occurrence of a path is another
// solution's table: its records are written in that solution, not through
// this one.
var ErrPathEndExternal = errors.New("the related record belongs to another solution")

// OnTransaction returns the service running on tx: every statement it makes,
// reads included, is part of that transaction (see dbal.TxDriver). The
// service's options carry over.
func (s *Service) OnTransaction(tx dbal.DatabaseDriver) *Service {
	c := *s
	c.driver = tx
	return &c
}

// PathTarget resolves the last occurrence side of path, seen from the occurrence
// contextName of tableName. Only the catalog (and table read access) is read.
func (s *Service) PathTarget(ctx context.Context, tableName, contextName string, path []string) (RelationSide, error) {
	w, err := s.walkOf(ctx, tableName, contextName, path)
	if err != nil {
		return RelationSide{}, err
	}
	return w.hops[len(w.hops)-1].to, nil
}

// PathEnd names the table of the last occurrence of path, seen from the
// occurrence contextName of tableName, and whether that occurrence is another
// solution's. Only the catalog is read.
func (s *Service) PathEnd(ctx context.Context, tableName, contextName string, path []string) (string, bool, error) {
	end, err := s.PathTarget(ctx, tableName, contextName, path)
	if err != nil {
		return "", false, err
	}
	return end.TableName, end.External != nil, nil
}

// UpdateFirstRelatedAlong writes updates to the first record at the end of
// path related to recordID, seen from contextName, provided that record is
// expectID: what a field several relationships away from a layout shows, as
// the person saw it when they typed. The record is read and written by this
// service, so it must run on a transaction (OnTransaction): the check and the
// write then commit or roll back together, and a concurrent change to the
// record read makes the commit fail rather than write the wrong record.
//
// When another record is first, nothing is written: the record there now (nil
// when there is none) is returned with ErrFirstRelatedChanged.
func (s *Service) UpdateFirstRelatedAlong(
	ctx context.Context, tableName, contextName string, path []string,
	recordID, expectID string, updates map[string]interface{},
) (updated, current map[string]interface{}, err error) {
	end, external, err := s.PathEnd(ctx, tableName, contextName, path)
	if err != nil {
		return nil, nil, err
	}
	if external {
		return nil, nil, ErrPathEndExternal
	}
	firsts, err := s.FirstRelatedAlong(ctx, tableName, contextName, path, []string{recordID})
	if err != nil {
		return nil, nil, err
	}
	current = firsts[recordID]
	if current == nil || fmt.Sprint(current["id"]) != expectID {
		return nil, current, ErrFirstRelatedChanged
	}
	updated, err = s.UpdateRow(ctx, end, expectID, updates)
	if err != nil {
		return nil, current, err
	}
	return updated, current, nil
}

// NoteWrite tells the request's change observer, if any, that table changed:
// for a write made beyond the table the request names, once it is committed
// (see WithChangeObserver), so the clients of the database reload it.
func NoteWrite(ctx context.Context, table string) {
	observeChange(ctx, "", table)
}
