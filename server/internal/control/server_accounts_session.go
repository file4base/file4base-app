package control

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

// serverAccountStamp fingerprints the state a session was opened with: the
// account's id and revision. Every security change to the account, including
// any change to its grants, raises its revision, which never goes back, so a
// session opened before the change is refused on its next request, even once
// the change is undone (an account disabled then enabled again, a grant
// removed then added back). Groups are reserved, so the stamp has no group
// revisions yet (spec 2.5).
func serverAccountStamp(accountID string, revision int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("server\x00%s\x00%d", accountID, revision)))
	return hex.EncodeToString(sum[:])
}

// newServerAccountID returns a random 128-bit id, in hexadecimal. It is made
// once with the account and never derived from the name, so an account
// created again under an old name is another account everywhere: its row in
// each database, and what that row owns, are not the old one's.
func newServerAccountID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("failed generating a server account id: %w", err)
	}
	return hex.EncodeToString(raw), nil
}
