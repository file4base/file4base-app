package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sync/atomic"

	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/telemetry"
)

// The legacy cutover (docs/specs/server_access_model.md, section 5). Until
// it, the stored super_owner flag, FILE4BASE_SUPER_OWNER and the owners of
// FILE4BASE_ADMIN_DATABASE grant server administration. The first console
// sign-in of an active administer_server account records the cutover in the
// control store; from then on none of the three grants anything, at any
// sign-in path, and the sessions that held that authority are revoked.
//
// The cutover stops the grants; it does not lift the protections around the
// legacy names. While FILE4BASE_ADMIN_DATABASE or FILE4BASE_SUPER_OWNER is
// set, its names stay reserved and its accounts stay out of database owners'
// reach, and an account with the stored flag stays protected until a server
// administrator clears the flag. A control store restored from before the
// cutover makes the legacy sources grant again, so these names must not have
// changed hands in between.

// codeLegacySuperOwnerRetired answers a change to the stored super-owner flag
// after the cutover.
const codeLegacySuperOwnerRetired = "legacy_super_owner_retired"

// codeServerRoleRequired answers a database drop by a database account after
// the cutover.
const codeServerRoleRequired = "server_role_required"

// legacyCutover tells whether the cutover happened. The control store is the
// authority; since the cutover never goes back, a store that said yes once
// is not asked again.
type legacyCutover struct {
	store *control.Store
	done  atomic.Bool
}

func newLegacyCutover(store *control.Store) *legacyCutover {
	return &legacyCutover{store: store}
}

// errNoCutoverState is the error of a handler built without the cutover:
// it refuses rather than grants.
var errNoCutoverState = errors.New("the legacy cutover state is not available")

// retired reports whether the legacy sources are retired. An error means the
// store could not be read: the caller refuses (503) rather than granting.
func (c *legacyCutover) retired(ctx context.Context) (bool, error) {
	if c == nil || c.store == nil {
		return false, errNoCutoverState
	}
	if c.done.Load() {
		return true, nil
	}
	rec, err := c.store.GetLegacyCutover(ctx)
	if err != nil {
		return false, err
	}
	if rec != nil {
		c.done.Store(true)
	}
	return rec != nil, nil
}

// legacyGrant applies the cutover to a super-owner value a legacy source
// computed: unchanged before the cutover, false after. Only a true value
// reads the cutover state. (A sign-in still reads the control store to tell a
// server account's name from a database account's, so with the store
// unreadable every sign-in is refused: spec 1.2.)
func (c *legacyCutover) legacyGrant(ctx context.Context, legacy bool) (bool, error) {
	if !legacy {
		return false, nil
	}
	retired, err := c.retired(ctx)
	if err != nil {
		return false, err
	}
	return !retired, nil
}

// writeLegacyCutoverUnavailable answers a decision that needs the cutover
// state when the control store cannot be read.
func writeLegacyCutoverUnavailable(w http.ResponseWriter, r *http.Request) {
	telemetry.WriteProblem(w, r, http.StatusServiceUnavailable, "Accounts Unavailable",
		"the server administration settings could not be read; try again shortly")
}

// completeLegacyCutover records the cutover for an administer_server account
// that has just signed in to the console, revokes every session that holds
// legacy super-owner authority, and audits the step. It does nothing once
// the cutover happened, or for an account without administer_server.
func (h *ServerAdminHandler) completeLegacyCutover(ctx context.Context, acc *control.ServerAccount) error {
	if h.cutover == nil || !acc.Active || !acc.HasRole(control.RoleAdministerServer) {
		return nil
	}
	if retired, err := h.cutover.retired(ctx); err != nil || retired {
		return err
	}
	rec, created, err := h.controlStore.CompleteLegacyCutover(ctx, acc.ID)
	if errors.Is(err, control.ErrCutoverNotAdministrator) {
		// The account changed since its password was checked: no cutover.
		return nil
	}
	if err != nil {
		return err
	}
	h.cutover.done.Store(true)
	revoked := h.sessions.RevokeLegacySuperOwners()
	if !created {
		return nil
	}
	details, _ := json.Marshal(map[string]any{"account_id": rec.AccountID, "sessions_revoked": revoked})
	h.recordAudit("server_access", "Retire Legacy Super-Owners", rec.AccountName, "", "legacy super-owners", "success", string(details))
	log.Printf("Cutover: %q signed in to the console; the stored super-owner flag, FILE4BASE_SUPER_OWNER and FILE4BASE_ADMIN_DATABASE no longer grant server administration (%d session(s) ended)", rec.AccountName, revoked)
	return nil
}

// legacySessionRetired reports whether a database-account session holds
// legacy super-owner authority that the cutover has retired. Such a session
// is revoked on its next request, which also catches a sign-in that raced
// the cutover.
func legacySessionRetired(ctx context.Context, c *legacyCutover, sess auth.Session) (bool, error) {
	if sess.ServerAccount != "" || !sess.SuperOwner {
		return false, nil
	}
	return c.retired(ctx)
}
