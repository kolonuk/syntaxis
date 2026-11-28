// SPDX-License-Identifier: GPL-2.0-or-later

package secrets

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"

	"github.com/kolonuk/syntaxis/internal/store"
	"github.com/kolonuk/syntaxis/internal/vault"
)

func vaultOf(b byte) *vault.Vault {
	v, _ := vault.New(bytes.Repeat([]byte{b}, 32))
	return v
}

func TestTheMasterKeyThatSealedTheDatabasePasses(t *testing.T) {
	s, st := newSvc(t)
	if got, err := CheckKey(ctx, st, s.Vault, true); err != nil || got != KeyNew {
		t.Fatalf("a new database: %v %v", got, err)
	}
	// the canary survives a restart: a new check with the same key finds it and passes
	if got, err := CheckKey(ctx, st, vaultOf(7), true); err != nil || got != KeyOK {
		t.Fatalf("the same key after a restart: %v %v", got, err)
	}
}

func TestAWrongMasterKeyIsDetectedAndCannotWrite(t *testing.T) {
	s, st := newSvc(t)
	if _, err := CheckKey(ctx, st, s.Vault, true); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, ScopeInstance, 0, "SYNTAXIS_SMTP_PASSWORD", "mail-value"); err != nil {
		t.Fatal(err)
	}
	before, _ := st.GetSecret(ctx, ScopeInstance, 0, "SYNTAXIS_SMTP_PASSWORD")

	wrong := vaultOf(9)
	got, err := CheckKey(ctx, st, wrong, true)
	if err != nil || got != KeyWrong {
		t.Fatalf("a wrong key: %v %v", got, err)
	}
	wrong.Lock()
	ws := &Service{Store: st, Vault: wrong}
	// nothing can be written with it, so nothing stored is overwritten or sealed twice
	if err := ws.Put(ctx, ScopeInstance, 0, "SYNTAXIS_SMTP_PASSWORD", "other"); !errors.Is(err, vault.ErrWrongMasterKey) {
		t.Fatalf("a write with a wrong key: %v", err)
	}
	if err := ws.Put(ctx, ScopeUser, 1, "NEW_SECRET", "x"); !errors.Is(err, vault.ErrWrongMasterKey) {
		t.Fatalf("a new secret with a wrong key: %v", err)
	}
	after, _ := st.GetSecret(ctx, ScopeInstance, 0, "SYNTAXIS_SMTP_PASSWORD")
	if !bytes.Equal(before.Ciphertext, after.Ciphertext) {
		t.Fatal("the stored secret changed")
	}
	if _, err := st.GetSecret(ctx, ScopeUser, 1, "NEW_SECRET"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a secret was written with the wrong key: %v", err)
	}
	// the right key still works afterwards
	if v, err := s.Get(ctx, ScopeInstance, 0, "SYNTAXIS_SMTP_PASSWORD"); err != nil || v != "mail-value" {
		t.Fatalf("%q %v", v, err)
	}
	// and no canary was replaced by the wrong key
	if got, _ := CheckKey(ctx, st, s.Vault, true); got != KeyOK {
		t.Fatalf("the right key after a wrong start: %v", got)
	}
}

// A database from before the canary existed: its existing secrets decide whether the key is right.
func TestAnOlderDatabaseIsCheckedAgainstItsExistingSecrets(t *testing.T) {
	st, err := store.OpenSQLite(filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	right := &Service{Store: st, Vault: vaultOf(7)}
	if err := right.Put(ctx, ScopeInstance, 0, "SYNTAXIS_SMTP_PASSWORD", "mail-value"); err != nil {
		t.Fatal(err)
	}
	// a read-only check (the doctor) never writes the canary
	if got, _ := CheckKey(ctx, st, vaultOf(7), false); got != KeyNew {
		t.Fatalf("no canary yet: %v", got)
	}
	if raw, _ := st.GetSetting(ctx, canarySetting, ""); raw != "" {
		t.Fatal("a read-only check wrote the canary")
	}
	// the wrong key is caught before any canary is made from it
	if got, _ := CheckKey(ctx, st, vaultOf(9), true); got != KeyWrong {
		t.Fatalf("the wrong key on an older database: %v", got)
	}
	if raw, _ := st.GetSetting(ctx, canarySetting, ""); raw != "" {
		t.Fatal("the wrong key made the canary")
	}
	// the right key makes it, and the wrong key is then caught by it
	if got, _ := CheckKey(ctx, st, vaultOf(7), true); got != KeyNew {
		t.Fatalf("the right key on an older database: %v", got)
	}
	if got, _ := CheckKey(ctx, st, vaultOf(9), true); got != KeyWrong {
		t.Fatalf("the wrong key after the canary exists: %v", got)
	}
}
