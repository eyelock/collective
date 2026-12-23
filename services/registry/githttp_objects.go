package main

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1" //nolint:gosec // git protocol requires SHA1; not used for security
	"encoding/binary"
	"fmt"
	"sort"
)

// gitObjectID is a raw 20-byte SHA1 object identifier.
type gitObjectID [20]byte

func (id gitObjectID) hex() string { return fmt.Sprintf("%x", id[:]) }

// hashObject computes the git SHA1 for a typed object.
func hashObject(objType string, data []byte) gitObjectID {
	h := sha1.New() //nolint:gosec
	_, _ = fmt.Fprintf(h, "%s %d\x00", objType, len(data))
	h.Write(data)
	var id gitObjectID
	copy(id[:], h.Sum(nil))
	return id
}

func blobID(content []byte) gitObjectID { return hashObject("blob", content) }

// gitTreeEntry is one entry in a git tree.
type gitTreeEntry struct {
	mode string // "100644" for file, "40000" for directory
	name string
	id   gitObjectID
}

// treeData encodes a sorted git tree object from its entries.
// Directories sort as name+"/" per git convention.
func treeData(entries []gitTreeEntry) []byte {
	sort.Slice(entries, func(i, j int) bool {
		ni, nj := entries[i].name, entries[j].name
		if entries[i].mode == "40000" {
			ni += "/"
		}
		if entries[j].mode == "40000" {
			nj += "/"
		}
		return ni < nj
	})
	var buf bytes.Buffer
	for _, e := range entries {
		buf.WriteString(e.mode)
		buf.WriteByte(' ')
		buf.WriteString(e.name)
		buf.WriteByte(0)
		buf.Write(e.id[:])
	}
	return buf.Bytes()
}

func treeID(entries []gitTreeEntry) gitObjectID {
	return hashObject("tree", treeData(entries))
}

// commitData builds a minimal git commit referencing treeHash.
func commitData(treeHash gitObjectID, message string) []byte {
	const author = "Collective <noreply@collective.local> 0 +0000"
	return []byte(fmt.Sprintf(
		"tree %s\nauthor %s\ncommitter %s\n\n%s\n",
		treeHash.hex(), author, author, message,
	))
}

// --- packfile ----------------------------------------------------------------

type packEntry struct {
	objType int // 1=commit 2=tree 3=blob
	data    []byte
}

// buildPackfile serialises objects into a PACK-format byte slice.
func buildPackfile(objects []packEntry) ([]byte, error) {
	// Collect all encoded object bytes first so we can hash them.
	var encoded [][]byte
	for _, o := range objects {
		b, err := encodePackObject(o.objType, o.data)
		if err != nil {
			return nil, err
		}
		encoded = append(encoded, b)
	}

	// Header: PACK + version 2 + object count.
	hdr := make([]byte, 12)
	copy(hdr, "PACK")
	binary.BigEndian.PutUint32(hdr[4:], 2)
	binary.BigEndian.PutUint32(hdr[8:], uint32(len(objects)))

	// Build body and feed everything into the trailing SHA1.
	h := sha1.New() //nolint:gosec
	h.Write(hdr)
	for _, b := range encoded {
		h.Write(b)
	}

	var out bytes.Buffer
	out.Write(hdr)
	for _, b := range encoded {
		out.Write(b)
	}
	out.Write(h.Sum(nil))
	return out.Bytes(), nil
}

// encodePackObject encodes one git object in packfile format:
// variable-length (type+size) header + zlib-compressed data.
func encodePackObject(objType int, data []byte) ([]byte, error) {
	var out bytes.Buffer

	size := len(data)
	// First byte: high bit = more bytes follow; bits 6-4 = type; bits 3-0 = size low nibble.
	first := byte((objType&0x7)<<4) | byte(size&0xf)
	size >>= 4
	if size == 0 {
		out.WriteByte(first)
	} else {
		out.WriteByte(first | 0x80)
		for size > 0 {
			b := byte(size & 0x7f)
			size >>= 7
			if size > 0 {
				b |= 0x80
			}
			out.WriteByte(b)
		}
	}

	var zb bytes.Buffer
	zw := zlib.NewWriter(&zb)
	if _, err := zw.Write(data); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	out.Write(zb.Bytes())
	return out.Bytes(), nil
}
