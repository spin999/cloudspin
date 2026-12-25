package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
)

// HashBytes returns the SHA-256 hex digest of data.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// HashValue hashes the canonical JSON form (RFC 8785) of v, so equal values have equal
// hashes whatever their field order or the getSpin version that computed them.
//
// It panics if v cannot be represented as JSON, which is a programming error: every
// caller passes one of this package's own types.
func HashValue(v any) string {
	data, err := json.Marshal(v)
	if err == nil {
		canonical := jsontext.Value(data)
		if err = canonical.Canonicalize(); err == nil {
			return HashBytes(canonical)
		}
	}
	panic(fmt.Sprintf("domain: cannot hash %T: %v", v, err))
}
