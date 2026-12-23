// buildExportZip assembles the export archive — a pure function so it's
// testable without any store or DB.
package dataexport

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
)

// buildExportZip writes one entry per domain file, each pretty-printed JSON
// so the archive is genuinely human-navigable (#326 — not a raw SQL dump).
// Deterministic file order (sorted names) so archives are diffable/testable.
func buildExportZip(files map[string]json.RawMessage) ([]byte, error) {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range names {
		var pretty bytes.Buffer
		if err := json.Indent(&pretty, files[name], "", "  "); err != nil {
			return nil, fmt.Errorf("indent %s: %w", name, err)
		}
		fw, err := zw.Create(name)
		if err != nil {
			return nil, fmt.Errorf("create %s: %w", name, err)
		}
		if _, err := fw.Write(pretty.Bytes()); err != nil {
			return nil, fmt.Errorf("write %s: %w", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		return nil, fmt.Errorf("close zip: %w", err)
	}
	return buf.Bytes(), nil
}
