// SPDX-License-Identifier: GPL-2.0-or-later

package auth

import (
	"errors"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/kolonuk/syntaxis/internal/store"
)

// A two-factor code works once: not again while it is still accepted for clocks that are off, not by
// way of a code from a clock that runs ahead, and not after a restart.
func TestATwoFactorCodeWorksOnce(t *testing.T) {
	f := newFixture(t)
	a := f.makeUser(t, "a@example.com")
	secret := f.enableTOTP(t, store.KindUser, a.ID)
	use := func(code string) error {
		r, err := f.s.Login(ctx, store.KindUser, a.Email, goodPW, "192.0.2.1")
		if err != nil {
			t.Fatal(err)
		}
		_, err = f.s.VerifyMFA(ctx, store.KindUser, r.SessionToken, code, "192.0.2.1")
		return err
	}
	for name, ahead := range map[string]time.Duration{"clock in step": 0, "clock ahead": 30 * time.Second, "clock behind": -30 * time.Second} {
		f.now = f.now.Add(10 * time.Minute)
		code, _ := totp.GenerateCode(secret, f.now.Add(ahead))
		if err := use(code); err != nil {
			t.Fatalf("%s: first use: %v", name, err)
		}
		for i := 0; i < 3; i++ {
			if i == 1 { // a restart: nothing is remembered in memory
				again := NewService(f.st, f.s.Vault, f.mail, f.s.BaseURL)
				again.Now = f.s.Now
				f.s = again
			}
			if err := use(code); !errors.Is(err, ErrInvalidCode) {
				t.Fatalf("%s: use %d: %v", name, i+2, err)
			}
			f.now = f.now.Add(30 * time.Second)
		}
		next, _ := totp.GenerateCode(secret, f.now)
		if err := use(next); err != nil {
			t.Fatalf("%s: the next code: %v", name, err)
		}
	}
}
