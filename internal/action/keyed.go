package action

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// An action proposed over the broker (doofer) is named by a key the
// controller chose ("sleep", "open_youtube") instead of the server's action
// id and version. The key is part of what the PC approves: the same
// definition under another key is another action.

const keyedHashDomain = "doofer action v1\n"

// MaxKeyLen bounds an action key.
const MaxKeyLen = 64

// ValidKey reports whether key is 1–64 characters of a-z, 0-9 and _, which
// also keeps it safe as a topic level.
func ValidKey(key string) bool {
	if key == "" || len(key) > MaxKeyLen {
		return false
	}
	for _, c := range key {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// ValidRunID reports whether id is 1–64 characters of A-Za-z0-9_-.
func ValidRunID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// KeyedHash is the fingerprint the PC approves for an action proposed under
// key: SHA-256 over a domain of its own, the key and the canonical JSON of
// the definition (whose server id and version are left out).
func KeyedHash(key string, d Definition) string {
	d.ActionID, d.Version = 0, 0
	b, err := json.Marshal(d)
	if err != nil {
		panic(err) // a struct of strings, ints and slices always marshals
	}
	h := sha256.New()
	h.Write([]byte(keyedHashDomain))
	h.Write([]byte(key))
	h.Write([]byte("\n"))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}
