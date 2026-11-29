package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/file4base/file4base-app/server/internal/auth"
	"github.com/file4base/file4base-app/server/internal/clientip"
	"github.com/file4base/file4base-app/server/internal/control"
	"github.com/file4base/file4base-app/server/internal/dbal"
	"github.com/file4base/file4base-app/server/internal/schema"
	"github.com/file4base/file4base-app/server/internal/telemetry"
)

// AuthMiddleware resolves the caller's session from the Authorization header
// and binds the request to the session's database.
type AuthMiddleware struct {
	sessions *auth.Store
	dbMgr    *dbal.MultiDatabaseManager
	// clientIP resolves the caller's address for session metadata, honouring
	// forwarding headers only from trusted proxies. A nil resolver falls back
	// to the direct peer address.
	clientIP *clientip.Resolver
	// serverAccounts checks the server accounts that sessions were opened
	// with. Nil means no server account can have a live session.
	serverAccounts serverAccountChecker
}

// serverAccountChecker is the part of the control store a session needs to
// confirm its server account is still valid for its database.
type serverAccountChecker interface {
	ServerAccountSessionStamp(ctx context.Context, accountID, database string) (string, error)
}

// currentStamp returns the stamp the session's account has now: from the
// server account for a server-account session, from the database row otherwise.
func (m *AuthMiddleware) currentStamp(ctx context.Context, sess auth.Session, driver dbal.DatabaseDriver) (string, error) {
	if sess.ServerAccount == "" {
		return schema.NewService(driver).CurrentAccountStamp(ctx, sess.UserID)
	}
	if m.serverAccounts == nil {
		return "", control.ErrServerAccountNotFound
	}
	return m.serverAccounts.ServerAccountSessionStamp(ctx, sess.ServerAccount, sess.Database)
}

// NewAuthMiddleware creates the session-resolving middleware.
func NewAuthMiddleware(sessions *auth.Store, dbMgr *dbal.MultiDatabaseManager) *AuthMiddleware {
	return &AuthMiddleware{sessions: sessions, dbMgr: dbMgr}
}

// bearerToken extracts the token from an "Authorization: Bearer <token>" header.
func bearerToken(r *http.Request) string {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return ""
	}
	return strings.TrimSpace(header[len(prefix):])
}

// requestedDatabase returns the database a client explicitly named on the request, if any.
func requestedDatabase(r *http.Request) string {
	if name := strings.TrimSpace(r.URL.Query().Get("database")); name != "" {
		return name
	}
	return strings.TrimSpace(r.Header.Get("X-Database-Name"))
}

func writeUnauthorized(w http.ResponseWriter, r *http.Request, detail string) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="file4base"`)
	telemetry.WriteProblem(w, r, http.StatusUnauthorized, "Authentication Required", detail)
}

func extractClientSessionMeta(r *http.Request, resolver *clientip.Resolver) (clientIP, webContainer, userAgent string) {
	// The client address is only derived from X-Forwarded-For / X-Real-IP when
	// the request arrived through a configured trusted proxy; otherwise those
	// headers are attacker-controlled and the direct peer address is used.
	clientIP = resolver.ClientIP(r)
	webContainer = strings.TrimSpace(r.Header.Get("X-Web-Container"))
	if webContainer == "" {
		if strings.Contains(strings.ToLower(r.UserAgent()), "dart") {
			webContainer = "desktop-native"
		} else {
			webContainer = "direct-api"
		}
	}
	userAgent = strings.TrimSpace(r.UserAgent())
	return clientIP, webContainer, userAgent
}

// attach loads the session for the request's bearer token into the context.
// It returns the request unchanged (ok=false) when there is no valid session.
func (m *AuthMiddleware) attach(w http.ResponseWriter, r *http.Request) (*http.Request, bool, bool) {
	token := bearerToken(r)
	if token == "" {
		return r, false, false
	}
	sess, ok := m.sessions.Get(token)
	if !ok {
		return r, false, false
	}

	driver, err := m.dbMgr.DriverFor(r.Context(), sess.Database)
	if err != nil {
		telemetry.WriteProblem(w, r, http.StatusServiceUnavailable, "Database Unavailable",
			"the database bound to this session is not reachable")
		return r, false, true
	}

	// The account must still be in the state the session was opened with:
	// this rejects sessions of deleted, disabled, demoted or re-passworded
	// accounts, including one created by a sign-in that raced a revocation.
	stamp, err := m.currentStamp(r.Context(), sess, driver)
	if err != nil && !errors.Is(err, schema.ErrAccountNotFound) && !errors.Is(err, control.ErrServerAccountNotFound) {
		telemetry.WriteProblem(w, r, http.StatusServiceUnavailable, "Database Unavailable",
			"the account of this session could not be checked")
		return r, false, true
	}
	if err != nil || stamp != sess.Stamp {
		m.sessions.Revoke(token)
		return r, false, false
	}

	clientIP, webContainer, userAgent := extractClientSessionMeta(r, m.clientIP)
	m.sessions.TouchMeta(token, clientIP, webContainer, userAgent)

	ctx := auth.WithSession(r.Context(), sess)
	ctx = auth.WithToken(ctx, token)
	ctx = dbal.WithDriver(ctx, driver)
	// The solutions the session's group is signed in to, for reads through
	// external table occurrences (#107).
	ctx = withPeers(ctx, newGroupPeers(m.sessions, m.dbMgr, sess.Group))
	return r.WithContext(ctx), true, false
}

// Authenticate rejects requests without a valid session. On success the
// request context carries the session and the driver of the session's
// database; a request can only ever reach the database it signed in to.
func (m *AuthMiddleware) Authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authed, ok, handled := m.attach(w, r)
		if handled {
			return
		}
		if !ok {
			writeUnauthorized(w, r, "a valid session token is required; sign in via POST /api/v1/auth/login")
			return
		}

		sess, _ := auth.FromContext(authed.Context())
		if requested := requestedDatabase(authed); requested != "" && !strings.EqualFold(requested, sess.Database) {
			telemetry.WriteProblem(w, r, http.StatusForbidden, "Forbidden",
				"this session is bound to another database; sign in to the requested database first")
			return
		}

		next.ServeHTTP(w, authed)
	})
}

// Optional attaches the session when a valid token is present and lets
// anonymous requests through. Used by the few public endpoints whose response
// is merely enriched for signed-in callers.
func (m *AuthMiddleware) Optional(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authed, _, handled := m.attach(w, r)
		if handled {
			return
		}
		next.ServeHTTP(w, authed)
	})
}

// RequireSession is the deny-by-default guard every protected route group
// installs: without a session and a request-scoped database driver in the
// context (both set by AuthMiddleware.Authenticate) the request is rejected.
func RequireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := auth.FromContext(r.Context()); !ok {
			writeUnauthorized(w, r, "a valid session token is required; sign in via POST /api/v1/auth/login")
			return
		}
		if _, ok := dbal.DriverFromContext(r.Context()); !ok {
			writeUnauthorized(w, r, "the session is not bound to a database")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireRole only lets sessions holding one of the given roles through.
func RequireRole(roles ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sess, ok := auth.FromContext(r.Context())
			if !ok {
				writeUnauthorized(w, r, "a valid session token is required; sign in via POST /api/v1/auth/login")
				return
			}
			for _, role := range roles {
				if sess.Role == role {
					next.ServeHTTP(w, r)
					return
				}
			}
			writeForbidden(w, r, "your role does not allow this operation")
		})
	}
}

// RequireAdmin lets owners and admins through.
func RequireAdmin(next http.Handler) http.Handler {
	return RequireRole(auth.RoleOwner, auth.RoleAdmin)(next)
}

// RequireOwner lets only owners through.
func RequireOwner(next http.Handler) http.Handler {
	return RequireRole(auth.RoleOwner)(next)
}

// RequireSuperOwner lets only super-owners through. Super-ownership is a
// per-account privilege that grants full, server-wide control, independent of
// the database the session signed in to. It is how the super-owner population
// manages itself once bootstrapped; it is not implied by the legacy
// FILE4BASE_ADMIN_DATABASE compatibility path.
func RequireSuperOwner(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !currentSession(r).SuperOwner {
			writeForbidden(w, r, "only a super-owner can perform this operation")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireCapability only lets sessions through whose role holds the given
// capability (see schema.Capabilities). Capabilities are actions the server
// performs, so this is the one place that can refuse them: a restriction
// applied in a client would be no restriction at all, since every client
// speaks to the same REST API.
func RequireCapability(capability string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sess, ok := auth.FromContext(r.Context())
			if !ok {
				writeUnauthorized(w, r, "a valid session token is required; sign in via POST /api/v1/auth/login")
				return
			}
			allowed, err := schemaService(r).RoleAllows(r.Context(), sess.Role, capability)
			if err != nil {
				telemetry.WriteInternalError(w, r, err)
				return
			}
			if !allowed {
				writeForbidden(w, r, "your role does not hold the "+capability+" privilege")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeForbidden(w http.ResponseWriter, r *http.Request, detail string) {
	telemetry.WriteProblem(w, r, http.StatusForbidden, "Forbidden", detail)
}

// RequireDesignUnlocked rejects design changes on a solution whose design has
// been permanently locked (#53). Record operations, searches, exports and
// account management remain available.
func RequireDesignUnlocked(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		locked, err := schemaService(r).IsDesignLocked(r.Context())
		if err != nil {
			telemetry.WriteInternalError(w, r, err)
			return
		}
		if locked {
			writeForbidden(w, r, "the design of this solution has been permanently locked")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// schemaService returns a schema service bound to the request's database.
// Callers sit behind RequireSession, which guarantees the driver is present.
func schemaService(r *http.Request) *schema.Service {
	driver, _ := dbal.DriverFromContext(r.Context())
	return schema.NewService(driver)
}

// currentSession returns the session of a request that passed RequireSession.
func currentSession(r *http.Request) auth.Session {
	sess, _ := auth.FromContext(r.Context())
	return sess
}
