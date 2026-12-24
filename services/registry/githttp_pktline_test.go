package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestPktLine_WritesCorrectFormat(t *testing.T) {
	var buf bytes.Buffer
	if err := pktLine(&buf, "hello\n"); err != nil {
		t.Fatal(err)
	}
	// "hello\n" = 6 chars; total = 6+4 = 10 = 0x000a → "000ahello\n"
	got := buf.String()
	if got != "000ahello\n" {
		t.Fatalf("pktLine: got %q, want %q", got, "000ahello\n")
	}
}

func TestPktFlush_WritesFourZeros(t *testing.T) {
	var buf bytes.Buffer
	if err := pktFlush(&buf); err != nil {
		t.Fatal(err)
	}
	if buf.String() != "0000" {
		t.Fatalf("pktFlush: got %q, want %q", buf.String(), "0000")
	}
}

func TestPktSideBand1_EmptyData(t *testing.T) {
	var buf bytes.Buffer
	if err := pktSideBand1(&buf, []byte{}); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Fatalf("pktSideBand1 with empty data should write nothing, wrote %d bytes", buf.Len())
	}
}

func TestPktSideBand1_NonEmpty(t *testing.T) {
	var buf bytes.Buffer
	data := []byte("pack data") // 9 bytes
	if err := pktSideBand1(&buf, data); err != nil {
		t.Fatal(err)
	}
	got := buf.Bytes()
	// Payload = 0x01 + 9 bytes = 10 bytes; frame len = 10+4 = 14 = 0x000e
	if string(got[:4]) != "000e" {
		t.Fatalf("pktSideBand1: wrong length prefix %q, want %q", string(got[:4]), "000e")
	}
	if got[4] != 0x01 {
		t.Fatalf("pktSideBand1: wrong channel byte: %x, want 0x01", got[4])
	}
	if string(got[5:]) != "pack data" {
		t.Fatalf("pktSideBand1: wrong data: %q", string(got[5:]))
	}
}

// git limits a pkt-line frame to 65520 bytes, length prefix and channel byte
// included, which leaves 65515 for data.
func TestPktSideBand1_LargestFrame(t *testing.T) {
	var buf bytes.Buffer
	data := bytes.Repeat([]byte{'x'}, maxSideBandData)
	if err := pktSideBand1(&buf, data); err != nil {
		t.Fatal(err)
	}
	want := append([]byte("fff0\x01"), data...)
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("pktSideBand1: got %d bytes starting %q, want %d bytes starting %q",
			buf.Len(), buf.Bytes()[:5], len(want), want[:5])
	}
}

func TestPktSideBand1_TooLarge(t *testing.T) {
	var buf bytes.Buffer
	if err := pktSideBand1(&buf, make([]byte, maxSideBandData+1)); err == nil {
		t.Fatal("pktSideBand1: want an error for data over the frame limit")
	}
	if buf.Len() != 0 {
		t.Fatalf("pktSideBand1: wrote %d bytes of a refused frame", buf.Len())
	}
}

func TestReadPktLines_RoundTrip(t *testing.T) {
	var buf bytes.Buffer
	_ = pktLine(&buf, "want abc123\n")
	_ = pktLine(&buf, "want def456\n")
	_ = pktFlush(&buf)

	lines, err := readPktLines(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines, got %d", len(lines))
	}
	if lines[0] != "want abc123\n" {
		t.Fatalf("line[0]: got %q, want %q", lines[0], "want abc123\n")
	}
	if lines[1] != "want def456\n" {
		t.Fatalf("line[1]: got %q, want %q", lines[1], "want def456\n")
	}
}

func TestReadPktLines_FlushOnly(t *testing.T) {
	var buf bytes.Buffer
	_ = pktFlush(&buf)
	lines, err := readPktLines(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 0 {
		t.Fatalf("expected 0 lines from flush-only stream, got %d", len(lines))
	}
}

func TestReadPktLines_ErrorOnShortRead(t *testing.T) {
	r := strings.NewReader("00") // only 2 bytes — too short for a 4-byte length prefix
	_, err := readPktLines(r)
	if err == nil {
		t.Fatal("expected error on short read, got nil")
	}
}
