package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestHashObject_KnownBlob(t *testing.T) {
	// The empty blob has a well-known SHA1 in git.
	id := hashObject("blob", []byte{})
	const want = "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391"
	if got := id.hex(); got != want {
		t.Fatalf("empty blob hash: got %s, want %s", got, want)
	}
}

func TestHashObject_Deterministic(t *testing.T) {
	a := hashObject("blob", []byte("hello world"))
	b := hashObject("blob", []byte("hello world"))
	if a != b {
		t.Fatal("hashObject is not deterministic")
	}
}

func TestBlobID(t *testing.T) {
	id := blobID([]byte("skill body content"))
	if id == (gitObjectID{}) {
		t.Fatal("blobID returned zero hash")
	}
}

func TestTreeData_SortsCorrectly(t *testing.T) {
	entries := []gitTreeEntry{
		{"100644", "z.txt", gitObjectID{}},
		{"40000", "a", gitObjectID{}}, // directory; for sorting appended "/" → "a/"
		{"100644", "a.txt", gitObjectID{}},
	}
	data := treeData(entries)
	if len(data) == 0 {
		t.Fatal("treeData should not be empty")
	}
	// "." (0x2e) < "/" (0x2f), so "a.txt" < "a/" < "z.txt".
	// First entry in binary data should be the plain-file "a.txt".
	const wantPrefix = "100644 a.txt\x00"
	if !bytes.HasPrefix(data, []byte(wantPrefix)) {
		t.Fatalf("expected first entry to be file 'a.txt', got prefix: %q", string(data[:min(20, len(data))]))
	}
}

func TestTreeData_Empty(t *testing.T) {
	data := treeData(nil)
	if len(data) != 0 {
		t.Fatal("treeData of empty entries should be empty")
	}
}

func TestTreeID_Deterministic(t *testing.T) {
	entries := []gitTreeEntry{
		{"100644", "README.md", blobID([]byte("# hi"))},
	}
	a := treeID(entries)
	b := treeID(entries)
	if a != b {
		t.Fatal("treeID is not deterministic")
	}
}

func TestCommitData_ContainsTreeAndMessage(t *testing.T) {
	treeHash := hashObject("tree", []byte{})
	msg := "initial commit"
	data := commitData(treeHash, msg)
	s := string(data)
	if !bytes.Contains(data, []byte("tree "+treeHash.hex())) {
		t.Fatalf("commitData missing tree line: %s", s)
	}
	if !bytes.Contains(data, []byte(msg)) {
		t.Fatalf("commitData missing message: %s", s)
	}
	if !bytes.Contains(data, []byte("author")) {
		t.Fatalf("commitData missing author: %s", s)
	}
}

func TestBuildPackfile_Header(t *testing.T) {
	objects := []packEntry{
		{3, []byte("blob 5\x00hello")},
		{3, []byte("blob 5\x00world")},
	}
	pack, err := buildPackfile(objects)
	if err != nil {
		t.Fatalf("buildPackfile: %v", err)
	}
	if len(pack) < 20 {
		t.Fatalf("packfile too short: %d bytes", len(pack))
	}
	if string(pack[:4]) != "PACK" {
		t.Fatalf("packfile missing PACK magic: %q", string(pack[:4]))
	}
	if binary.BigEndian.Uint32(pack[4:8]) != 2 {
		t.Fatalf("packfile version should be 2, got %d", binary.BigEndian.Uint32(pack[4:8]))
	}
	if binary.BigEndian.Uint32(pack[8:12]) != 2 {
		t.Fatalf("packfile count should be 2, got %d", binary.BigEndian.Uint32(pack[8:12]))
	}
}

func TestBuildPackfile_HasTrailingChecksum(t *testing.T) {
	pack, err := buildPackfile([]packEntry{{3, []byte("data")}})
	if err != nil {
		t.Fatalf("buildPackfile: %v", err)
	}
	// SHA1 is 20 bytes at the end
	if len(pack) < 32 {
		t.Fatalf("packfile too short to have trailing SHA1: %d bytes", len(pack))
	}
	// Rebuild to verify trailing hash is non-zero.
	trailing := pack[len(pack)-20:]
	allZero := true
	for _, b := range trailing {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		t.Fatal("packfile trailing SHA1 should not be all-zero")
	}
}

func TestEncodePackObject_SmallData(t *testing.T) {
	// 2 bytes of data: type=3 (blob), size=2 → first byte = (3<<4)|2 = 0x32, no MSB set
	encoded, err := encodePackObject(3, []byte("hi"))
	if err != nil {
		t.Fatalf("encodePackObject: %v", err)
	}
	if len(encoded) == 0 {
		t.Fatal("encodePackObject returned empty bytes")
	}
	if encoded[0] != 0x32 {
		t.Fatalf("first byte: got %02x, want 0x32", encoded[0])
	}
	if encoded[0]&0x80 != 0 {
		t.Fatal("MSB should not be set for small data")
	}
}

func TestEncodePackObject_LargeData(t *testing.T) {
	// 32 bytes triggers multi-byte size encoding (size > 15)
	data := make([]byte, 32)
	encoded, err := encodePackObject(3, data)
	if err != nil {
		t.Fatalf("encodePackObject: %v", err)
	}
	if len(encoded) == 0 {
		t.Fatal("encodePackObject returned empty bytes")
	}
	if encoded[0]&0x80 == 0 {
		t.Fatal("MSB should be set in first byte for large data (continuation)")
	}
}

func TestEncodePackObject_IsCompressed(t *testing.T) {
	// The output after the header bytes is zlib-compressed; starts with 0x78.
	data := []byte("some skill content that compresses well well well")
	encoded, err := encodePackObject(3, data)
	if err != nil {
		t.Fatalf("encodePackObject: %v", err)
	}
	// Find zlib magic after the variable-length header
	var i int
	for i = 0; i < len(encoded) && i < 4; i++ {
		if encoded[i]&0x80 == 0 {
			i++ // last header byte
			break
		}
	}
	if i >= len(encoded) {
		t.Fatal("no zlib data found after header")
	}
	if encoded[i] != 0x78 {
		t.Fatalf("zlib magic: got %02x, want 0x78", encoded[i])
	}
}
