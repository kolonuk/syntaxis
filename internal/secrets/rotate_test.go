// SPDX-License-Identifier: GPL-2.0-or-later

package secrets

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/kolonuk/syntaxis/internal/signing"
	"github.com/kolonuk/syntaxis/internal/store"
	"github.com/kolonuk/syntaxis/internal/vault"
)

// A database with one of everything the master key seals.
func sealedFixture(t *testing.T) (*Service, *store.SQLite, func(v *vault.Vault) map[string]string) {
	t.Helper()
	s, st := newSvc(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	seal := func(pt, aad string) []byte {
		ct, err := s.Vault.Seal([]byte(pt), aad)
		must(err)
		return ct
	}
	if k, err := CheckKey(ctx, st, s.Vault, true); err != nil || k != KeyNew {
		t.Fatalf("%v %v", k, err)
	}
	must(s.Put(ctx, ScopeInstance, 0, "PROV", "instance-value-1"))
	must(s.Put(ctx, ScopeUser, 1, "TOK", "user-one-value-1"))
	adminID, err := st.CreateAccount(ctx, store.Account{Kind: store.KindAdmin, Email: "a@example.com", Name: "A"})
	must(err)
	userID, err := st.CreateAccount(ctx, store.Account{Kind: store.KindUser, Email: "u@example.com", Name: "U"})
	must(err)
	for kind, id := range map[string]int64{store.KindAdmin: adminID, store.KindUser: userID} {
		a, err := st.GetAccount(ctx, kind, id)
		must(err)
		a.TOTPSecret, a.TOTPEnabled = seal("seed-of-"+kind, vault.AADTOTP(kind, id)), true
		must(st.UpdateAccount(ctx, *a))
	}
	pid, err := st.UpsertProvider(ctx, store.Provider{Name: "llm", Kind: "openai", BaseURL: "https://llm.internal", APIKeyEnc: seal("provider-key", vault.AADProvider("llm")), Enabled: true})
	must(err)
	must(st.CreateShare(ctx, store.Share{ID: "sh1", SessionID: "s", UserID: userID, Name: "n", TokenHash: "h", TokenEnc: seal("share-token", vault.AADShare("sh1")), ExpiresAt: time.Now().Add(time.Hour)}))
	if _, err := (&signing.Service{Store: st, Vault: s.Vault}).EnsureKey(ctx, userID); err != nil {
		t.Fatal(err)
	}
	// what each value opens to with a given key ("" = it does not open)
	read := func(v *vault.Vault) map[string]string {
		open := func(ct []byte, aad string) string {
			pt, err := v.Open(ct, aad)
			if err != nil {
				return ""
			}
			return string(pt)
		}
		out := map[string]string{}
		svc := &Service{Store: st, Vault: v}
		out["instance"], _ = svc.Get(ctx, ScopeInstance, 0, "PROV")
		out["user"], _ = svc.Get(ctx, ScopeUser, 1, "TOK")
		ad, _ := st.GetAccount(ctx, store.KindAdmin, adminID)
		out["admin 2fa"] = open(ad.TOTPSecret, vault.AADTOTP(store.KindAdmin, adminID))
		us, _ := st.GetAccount(ctx, store.KindUser, userID)
		out["user 2fa"] = open(us.TOTPSecret, vault.AADTOTP(store.KindUser, userID))
		p, _ := st.GetProvider(ctx, pid)
		out["provider"] = open(p.APIKeyEnc, vault.AADProvider("llm"))
		sh, _ := st.GetShare(ctx, "sh1")
		out["share"] = open(sh.TokenEnc, vault.AADShare("sh1"))
		if _, err := (&signing.Service{Store: st, Vault: v}).Sign(ctx, userID, []byte("x")); err == nil {
			out["signing"] = "signs"
		} else {
			out["signing"] = ""
		}
		return out
	}
	return s, st, read
}

func TestRotateAllMovesEverythingAndTheServerAcceptsTheNewKey(t *testing.T) {
	s, st, read := sealedFixture(t)
	before := read(s.Vault)
	next, _ := vault.New(bytes.Repeat([]byte{9}, 32))
	res, err := RotateAll(ctx, st, s.Vault, next)
	if err != nil || res.Resealed != 7 || len(res.Unreadable) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	after, old := read(next), read(s.Vault)
	for k, v := range before {
		if v == "" || after[k] != v {
			t.Errorf("%s: %q with the old key, %q after the rotation with the new one", k, v, after[k])
		}
		if old[k] != "" {
			t.Errorf("%s still opens with the old key", k)
		}
	}
	// this is what the server does when it starts: a wrong answer locks the vault
	if k, err := CheckKey(ctx, st, next, true); err != nil || k != KeyOK {
		t.Fatalf("the new key is not accepted at start-up: %v %v", k, err)
	}
	if k, _ := CheckKey(ctx, st, s.Vault, true); k != KeyWrong {
		t.Fatal("the old key is still accepted")
	}
}

func TestRotateAllWithTheWrongOldKeyChangesNothing(t *testing.T) {
	s, st, read := sealedFixture(t)
	before := read(s.Vault)
	wrong, _ := vault.New(bytes.Repeat([]byte{1}, 32))
	next, _ := vault.New(bytes.Repeat([]byte{9}, 32))
	if _, err := RotateAll(ctx, st, wrong, next); !errors.Is(err, ErrOldKey) {
		t.Fatalf("%v", err)
	}
	for k, v := range read(s.Vault) {
		if v != before[k] {
			t.Errorf("%s changed", k)
		}
	}
}

// A failure part of the way through leaves the whole database on the old key.
func TestRotateAllIsAllOrNothing(t *testing.T) {
	s, st, read := sealedFixture(t)
	before := read(s.Vault)
	next, _ := vault.New(bytes.Repeat([]byte{9}, 32))
	next.Lock() // refuses to seal, as a failing disk would refuse to write
	if _, err := RotateAll(ctx, st, s.Vault, next); err == nil {
		t.Fatal("no error")
	}
	n := 0
	stop := errors.New("stop")
	next, _ = vault.New(bytes.Repeat([]byte{9}, 32))
	if err := st.Reseal(ctx, nil, func(v store.Sealed) ([]byte, error) {
		if n++; n > 4 {
			return nil, stop
		}
		return []byte("overwritten"), nil
	}); !errors.Is(err, stop) {
		t.Fatalf("%v", err)
	}
	for k, v := range read(s.Vault) {
		if v != before[k] {
			t.Errorf("%s changed by a rotation that failed", k)
		}
	}
}

// A value the old key cannot open is reported and does not stop the rest.
func TestRotateAllReportsWhatWasAlreadyUnreadable(t *testing.T) {
	s, st, read := sealedFixture(t)
	ps, _ := st.ListProviders(ctx)
	ps[0].Name = "renamed" // the key was sealed under the old name
	if _, err := st.UpsertProvider(ctx, ps[0]); err != nil {
		t.Fatal(err)
	}
	next, _ := vault.New(bytes.Repeat([]byte{9}, 32))
	res, err := RotateAll(ctx, st, s.Vault, next)
	if err != nil || len(res.Unreadable) != 1 || res.Unreadable[0] != "API key of provider renamed" {
		t.Fatalf("%+v %v", res, err)
	}
	if read(next)["admin 2fa"] == "" {
		t.Fatal("the rest was not rotated")
	}
}
