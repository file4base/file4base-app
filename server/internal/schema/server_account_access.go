package schema

import "context"

// The record access of a server account's row (a mirror row) comes from the
// grant the control store resolved for the session, never from the
// database's permission tables: an owner of the database cannot widen or
// narrow a server account by editing them (docs/specs/server_access_model.md
// 2.6). Phase A has no table or layout overrides, so every table and layout
// has the grant's level. A mirror row with no grant in the context has no
// access at all (deny by default).

type serverAccountLevelKey struct{}

type serverAccountLevel struct {
	userID string
	level  string
}

// WithServerAccountLevel records the grant level of the server-account
// session whose row is userID, for the access checks of the request.
func WithServerAccountLevel(ctx context.Context, userID, level string) context.Context {
	return context.WithValue(ctx, serverAccountLevelKey{}, serverAccountLevel{userID: userID, level: level})
}

// mirrorAccess is the table and layout access of a mirror row: the level of
// the grant in the context for that very row, none otherwise.
func mirrorAccess(ctx context.Context, userID string) string {
	v, ok := ctx.Value(serverAccountLevelKey{}).(serverAccountLevel)
	if !ok || v.userID != userID {
		return AccessNone
	}
	switch v.level {
	case "read_only":
		return AccessReadOnly
	case "read_write", "full":
		return AccessReadWrite
	}
	return AccessNone
}

// ServerGrantAllows reports whether a server-account session holds a
// capability: bulk_export and bulk_import come from its grant's export and
// import, never from the database's privilege sets, and fmrest, which is
// the reserved paths.data_api, is never held.
func ServerGrantAllows(export, imports bool, capability string) bool {
	switch capability {
	case CapabilityBulkExport:
		return export
	case CapabilityBulkImport:
		return imports
	}
	return false
}
