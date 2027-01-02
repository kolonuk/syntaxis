// SPDX-License-Identifier: GPL-2.0-or-later

package secrets

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/kolonuk/syntaxis/internal/signing"
	"github.com/kolonuk/syntaxis/internal/store"
	"github.com/kolonuk/syntaxis/internal/vault"
)

// Rotated says what RotateAll did.
type Rotated struct {
	Resealed int
	// Unreadable names values the old key could not open either. They were already lost before the
	// rotation (a provider key whose provider was renamed, say) and are left as they were.
	Unreadable []string
}

// ErrOldKey means the key given as the old one is not the key the database was sealed with.
var ErrOldKey = errors.New("the old key is not the one this database was sealed with; nothing was changed")

// RotateAll moves everything sealed with the master key from old to next: users' and instance secrets,
// two-factor seeds, provider keys, signing keys, shared links and the value the key is checked against
// at start-up. It is one transaction, so a failure leaves the database on the old key. Run it while
// the server is stopped: a running server keeps sealing with the old key.
func RotateAll(ctx context.Context, st store.Store, old, next *vault.Vault) (Rotated, error) {
	// CheckKey also creates the check value in a database that has none, so the new key always has one
	status, err := CheckKey(ctx, st, old, true)
	if err != nil {
		return Rotated{}, err
	}
	if status == KeyWrong {
		return Rotated{}, ErrOldKey
	}
	var res Rotated
	err = st.Reseal(ctx, []string{canarySetting}, func(s store.Sealed) ([]byte, error) {
		ct, aad := s.Value, ""
		switch s.Kind {
		case store.SealedSecret:
			aad = vault.AADSecret(s.Scope, s.Owner, s.Name)
			if s.Scope == signing.ScopeSigning {
				aad = vault.AADSigning(s.Owner)
			}
		case store.SealedTOTP:
			aad = vault.AADTOTP(s.Scope, s.Owner)
		case store.SealedProvider:
			aad = vault.AADProvider(s.Name)
		case store.SealedShare:
			aad = vault.AADShare(s.Name)
		case store.SealedSetting:
			aad = canaryAAD
			if ct, err = base64.StdEncoding.DecodeString(string(s.Value)); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unknown kind of sealed value %q", s.Kind)
		}
		out, err := vault.Rotate(old, next, ct, aad)
		if errors.Is(err, vault.ErrDecrypt) && s.Kind != store.SealedSetting {
			res.Unreadable = append(res.Unreadable, describeSealed(s))
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if s.Kind == store.SealedSetting {
			return []byte(base64.StdEncoding.EncodeToString(out)), nil
		}
		res.Resealed++
		return out, nil
	})
	if err != nil {
		return Rotated{}, fmt.Errorf("nothing was changed: %w", err)
	}
	return res, nil
}

func describeSealed(s store.Sealed) string {
	switch s.Kind {
	case store.SealedTOTP:
		return fmt.Sprintf("two-factor seed of %s %d", s.Scope, s.Owner)
	case store.SealedProvider:
		return "API key of provider " + s.Name
	case store.SealedShare:
		return "shared link " + s.Name
	}
	return fmt.Sprintf("secret %s of %s %d", s.Name, s.Scope, s.Owner)
}
