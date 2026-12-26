package skills

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// ContentHash is a skill version's content identity (ADR-0186 §3): a hash of
// the PLAINTEXT body plus canonicalised frontmatter and evals_json. The same
// content yields the same hash in every workspace, which is what lets
// evidence travel with a skill copied through the marketplace (ADR-0187 §2).
// It changes iff the content does — re-saving identical text keeps the hash,
// unlike a ciphertext hash, which a fresh IV changes on every save.
//
// The hash is server-internal: never return it on a cross-tenant surface, or it
// confirms a guess about another workspace's private skill.
//
// Each field is length-prefixed so no two different contents can concatenate
// to the same bytes. JSON is canonicalised (object keys sorted, insignificant
// whitespace dropped, numbers kept verbatim) so key order and formatting never
// change the identity; absent, null and empty JSON all canonicalise to {}.
func ContentHash(body, frontmatter, evalsJSON []byte) (string, error) {
	fm, err := canonicalJSON(frontmatter)
	if err != nil {
		return "", fmt.Errorf("skills: content hash: frontmatter: %w", err)
	}
	ev, err := canonicalJSON(evalsJSON)
	if err != nil {
		return "", fmt.Errorf("skills: content hash: evals_json: %w", err)
	}
	h := sha256.New()
	h.Write([]byte("collective.skill.v1"))
	for _, field := range [][]byte{body, fm, ev} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(field)))
		h.Write(n[:])
		h.Write(field)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func canonicalJSON(raw []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []byte("{}"), nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("trailing data after JSON value")
	}
	// encoding/json marshals map keys in sorted order, which is the canonical form.
	return json.Marshal(v)
}
