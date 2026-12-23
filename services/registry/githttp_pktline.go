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

// maxSideBandData is the most data one side-band-64k frame can carry: git caps
// a pkt-line at 65520 bytes, less the 4-byte length prefix and the channel byte.
const maxSideBandData = 65520 - 4 - 1

// pktSideBand1 wraps data in sideband channel 1 (pack data).
// Each call produces one pkt-line frame on channel 1, so data longer than
// maxSideBandData is refused and nothing is written.
func pktSideBand1(w io.Writer, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if len(data) > maxSideBandData {
		return fmt.Errorf("pktline: %d bytes of side-band data, limit %d", len(data), maxSideBandData)
	}
	if _, err := fmt.Fprintf(w, "%04x\x01", len(data)+5); err != nil {
		return err
	}
	_, err := w.Write(data)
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
