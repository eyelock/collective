package main

import (
	"fmt"
	"io"
)

// pktLine writes a single pkt-line frame to w.
// A zero-length line is illegal; use pktFlush instead.
func pktLine(w io.Writer, s string) error {
	_, err := fmt.Fprintf(w, "%04x%s", len(s)+4, s)
	return err
}

// pktFlush writes the flush packet (0000) to w.
func pktFlush(w io.Writer) error {
	_, err := io.WriteString(w, "0000")
	return err
}

// pktSideBand1 wraps data in sideband channel 1 (pack data).
// Each call produces one pkt-line frame on channel 1.
func pktSideBand1(w io.Writer, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	frame := make([]byte, 1+len(data))
	frame[0] = 0x01
	copy(frame[1:], data)
	_, err := fmt.Fprintf(w, "%04x", len(frame)+4)
	if err != nil {
		return err
	}
	_, err = w.Write(frame)
	return err
}

// readPktLines reads all pkt-lines from r until a flush packet, collecting
// the raw line content (without the length prefix) into a slice.
func readPktLines(r io.Reader) ([]string, error) {
	var lines []string
	lenBuf := make([]byte, 4)
	for {
		if _, err := io.ReadFull(r, lenBuf); err != nil {
			return lines, err
		}
		var n int
		if _, err := fmt.Sscanf(string(lenBuf), "%04x", &n); err != nil {
			return lines, fmt.Errorf("pktline: bad length %q", lenBuf)
		}
		if n == 0 { // flush
			return lines, nil
		}
		if n < 4 {
			return lines, fmt.Errorf("pktline: length %d < 4", n)
		}
		payload := make([]byte, n-4)
		if _, err := io.ReadFull(r, payload); err != nil {
			return lines, err
		}
		lines = append(lines, string(payload))
	}
}
