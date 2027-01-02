// SPDX-License-Identifier: GPL-2.0-or-later

package store

import (
	"strings"
	"testing"
)

// Every BLOB column in the schema holds something sealed with the master key. One that Reseal does not
// know would become unreadable when the key is rotated, so a new one must be added to sealedSources.
func TestEverySealedColumnIsResealed(t *testing.T) {
	s := open(t)
	tables, err := tableNames(ctx, s.db)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, tb := range tables {
		rows, err := s.db.QueryContext(ctx, `SELECT name FROM pragma_table_info(?) WHERE upper(type)='BLOB'`, tb)
		if err != nil {
			t.Fatal(err)
		}
		var cols []string
		for rows.Next() {
			var c string
			_ = rows.Scan(&c)
			cols = append(cols, c)
		}
		_ = rows.Close()
		for _, c := range cols {
			found++
			known := false
			for _, src := range sealedSources {
				known = known || strings.HasPrefix(src.update, "UPDATE "+tb+" SET "+c+"=")
			}
			if !known {
				t.Errorf("%s.%s is not resealed when the master key is rotated", tb, c)
			}
		}
	}
	if found != len(sealedSources) {
		t.Errorf("%d sealed columns in the schema, %d in the list", found, len(sealedSources))
	}
}
