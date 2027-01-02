// SPDX-License-Identifier: GPL-2.0-or-later

package auth

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kolonuk/syntaxis/internal/store"
)

// together runs f n times at the same moment and counts the calls that were checked (not locked out).
func together(n int, f func(i int) error) int {
	var checked atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if err := f(i); !errors.Is(err, ErrLocked) {
				checked.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	return int(checked.Load())
}

// Guesses sent at once must not get past the limit that holds for guesses sent one by one.
func TestParallelGuessesStayWithinTheLimit(t *testing.T) {
	f := newFixture(t)
	a := f.makeUser(t, "a@example.com")
	f.enableTOTP(t, store.KindUser, a.ID)
	f.now = f.now.Add(5 * time.Minute)
	r, err := f.s.Login(ctx, store.KindUser, a.Email, goodPW, "192.0.2.1")
	if err != nil {
		t.Fatal(err)
	}
	if n := together(200, func(int) error {
		_, err := f.s.VerifyMFA(ctx, store.KindUser, r.SessionToken, "000000", "192.0.2.1")
		return err
	}); n != MaxFailures {
		t.Errorf("%d two-factor guesses were checked, want %d", n, MaxFailures)
	}
	// one account from many addresses
	if n := together(40, func(i int) error {
		_, err := f.s.Login(ctx, store.KindUser, a.Email, "wrong", "192.0.2."+string(rune('a'+i%26))+string(rune('a'+i/26)))
		return err
	}); n != MaxFailures {
		t.Errorf("%d passwords were checked for one account, want %d", n, MaxFailures)
	}
	// many accounts from one address
	if n := together(40, func(i int) error {
		_, err := f.s.Login(ctx, store.KindUser, string(rune('a'+i%26))+string(rune('a'+i/26))+"@example.com", "wrong", "198.51.100.7")
		return err
	}); n != MaxFailures {
		t.Errorf("%d passwords were checked from one address, want %d", n, MaxFailures)
	}
}

// A correct sign-in is not a failure: it must not count towards the address's limit, even as the last
// one allowed, and a locked account must not use up the address's attempts.
func TestSuccessfulSignInsDoNotLockAnAddress(t *testing.T) {
	f := newFixture(t)
	a := f.makeUser(t, "a@example.com")
	for i := 0; i < MaxFailures-1; i++ {
		_, _ = f.s.Login(ctx, store.KindUser, "nobody@example.com", "wrong", "192.0.2.1")
	}
	for i := 0; i < 3*MaxFailures; i++ {
		if _, err := f.s.Login(ctx, store.KindUser, a.Email, goodPW, "192.0.2.1"); err != nil {
			t.Fatalf("sign-in %d: %v", i, err)
		}
	}
	if _, err := f.s.Login(ctx, store.KindUser, "nobody@example.com", "wrong", "192.0.2.1"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("the last allowed failure: %v", err)
	}
	if _, err := f.s.Login(ctx, store.KindUser, a.Email, goodPW, "192.0.2.1"); !errors.Is(err, ErrLocked) {
		t.Fatalf("the address is not locked: %v", err)
	}
	f.now = f.now.Add(LockoutDuration + time.Second)
	if _, err := f.s.Login(ctx, store.KindUser, a.Email, goodPW, "192.0.2.1"); err != nil {
		t.Fatalf("after the lock: %v", err)
	}
}

func TestOnlyTheNewestLinkWorksAndOnlyOnce(t *testing.T) {
	f := newFixture(t)
	id, _, err := f.s.InviteUser(ctx, 1, "a@example.com", "Test Person")
	if err != nil {
		t.Fatal(err)
	}
	first := f.lastToken(t)
	if _, err := f.s.ResendInvite(ctx, 1, id); err != nil {
		t.Fatal(err)
	}
	second := f.lastToken(t)
	if _, err := f.s.CompleteToken(ctx, TokenInvite, first, goodPW); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("the replaced invite still works: %v", err)
	}
	if _, err := f.s.CompleteToken(ctx, TokenInvite, second, goodPW); err != nil {
		t.Fatal(err)
	}
	// resets: the same, and a used link takes the others with it
	_ = f.s.RequestReset(ctx, "a@example.com")
	r1 := f.lastToken(t)
	_ = f.s.RequestReset(ctx, "a@example.com")
	r2 := f.lastToken(t)
	if _, err := f.s.CompleteToken(ctx, TokenReset, r1, "another good passphrase 9"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("the replaced reset link still works: %v", err)
	}
	if _, err := f.s.CompleteToken(ctx, TokenReset, r2, "another good passphrase 9"); err != nil {
		t.Fatal(err)
	}
}

// An invite left over from before links were voided (or made by a race) must not change the password
// of an account that already has one.
func TestAnInviteNeverChangesAnExistingPassword(t *testing.T) {
	f := newFixture(t)
	a := f.makeUser(t, "a@example.com")
	tok, hash, _ := NewToken()
	if err := f.st.PutToken(ctx, store.Token{Hash: hash, Kind: TokenInvite, UserID: a.ID, ExpiresAt: f.now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CompleteToken(ctx, TokenInvite, tok, "another good passphrase 9"); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("%v", err)
	}
	if _, err := f.s.Login(ctx, store.KindUser, a.Email, goodPW, "192.0.2.1"); err != nil {
		t.Fatalf("the password changed: %v", err)
	}
}

// Admins and users are numbered separately: a user's link must not void an admin's.
func TestLinksOfAdminsAndUsersAreSeparate(t *testing.T) {
	f := newFixture(t)
	adminID, setup, err := f.s.AdminSetupLink(ctx, "admin@example.com", "Admin Person", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	userID, _, err := f.s.InviteUser(ctx, 1, "a@example.com", "Test Person")
	if err != nil || adminID != userID {
		t.Fatalf("the ids must be equal for this test: %d %d %v", adminID, userID, err)
	}
	if _, err := f.s.CompleteToken(ctx, TokenAdminSetup, setup, goodPW); err != nil {
		t.Fatalf("the admin's link was voided by a user's invite: %v", err)
	}
	if _, err := f.s.CompleteToken(ctx, TokenInvite, f.lastToken(t), goodPW); err != nil {
		t.Fatalf("the user's link was voided by the admin's: %v", err)
	}
}
