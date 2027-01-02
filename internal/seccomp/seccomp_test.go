// SPDX-License-Identifier: GPL-2.0-or-later

package seccomp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

type profile struct {
	DefaultAction string `json:"defaultAction"`
	Syscalls      []map[string]any
}

// The filter is Docker's, which refuses what it does not list, with one rule added and nothing removed.
func TestFilterIsDockersDefaultPlusTheBuildCalls(t *testing.T) {
	var base, got profile
	if err := json.Unmarshal(dockerDefault, &base); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(Option, "seccomp=")), &got); err != nil {
		t.Fatal(err)
	}
	if got.DefaultAction != "SCMP_ACT_ERRNO" {
		t.Fatalf("calls that are not listed: %s", got.DefaultAction)
	}
	n := len(base.Syscalls)
	if len(got.Syscalls) != n+1 || !reflect.DeepEqual(got.Syscalls[:n], base.Syscalls) {
		t.Fatal("the default's own rules changed")
	}
	want := map[string]any{"action": "SCMP_ACT_ALLOW", "names": []any{"clone", "unshare", "mount", "umount2", "pivot_root", "chroot", "sethostname", "keyctl"}}
	if !reflect.DeepEqual(got.Syscalls[n], want) {
		t.Fatalf("added: %v", got.Syscalls[n])
	}
	if build() != strings.TrimPrefix(Option, "seccomp=") {
		t.Fatal("the text differs between runs, so the proxy would refuse it")
	}
}
