// SPDX-License-Identifier: GPL-2.0-or-later

package secrets

import (
	"context"
	"encoding/base64"
	"errors"

	"github.com/kolonuk/syntaxis/internal/store"
	"github.com/kolonuk/syntaxis/internal/vault"
)

// canarySetting holds a small value sealed with the master key. Opening it proves the key in use is
// the one the database was sealed with.
const (
	canarySetting = "master_key_canary"
	canaryAAD     = "master-key-canary"
	canaryValue   = "syntaxis"
)

// KeyStatus is the result of checking the master key against the database.
type KeyStatus int

// The possible results.
const (
	// KeyOK: the canary opens with this key.
	KeyOK KeyStatus = iota
	// KeyNew: nothing in the database was sealed yet, so any key is the right one (the canary is
	// written when the check is allowed to create it).
	KeyNew
	// KeyWrong: the database holds data this key cannot open.
	KeyWrong
)

// CheckKey compares the vault's master key with the database. With create set, a database that was
// never sealed gets its canary now. A database from before the canary existed is checked against its
// existing instance secrets and provider keys first: if those do not open, the key is wrong and no
// canary is written. Only a wrong key leaves the vault locked for writing (see vault.Lock), which the
// caller does.
func CheckKey(ctx context.Context, st store.Store, v *vault.Vault, create bool) (KeyStatus, error) {
	raw, err := st.GetSetting(ctx, canarySetting, "")
	if err != nil {
		return KeyOK, err
	}
	if raw != "" {
		ct, err := base64.StdEncoding.DecodeString(raw)
		if err != nil {
			return KeyWrong, nil
		}
		if pt, err := v.Open(ct, canaryAAD); err != nil || string(pt) != canaryValue {
			return KeyWrong, nil
		}
		return KeyOK, nil
	}
	// no canary yet: an existing sealed row decides whether this key is the right one
	if sealed, opens, err := probeExisting(ctx, st, v); err != nil {
		return KeyOK, err
	} else if sealed && !opens {
		return KeyWrong, nil
	}
	if !create {
		return KeyNew, nil
	}
	ct, err := v.Seal([]byte(canaryValue), canaryAAD)
	if err != nil {
		return KeyOK, err
	}
	if err := st.SetSetting(ctx, canarySetting, base64.StdEncoding.EncodeToString(ct)); err != nil {
		return KeyOK, err
	}
	return KeyNew, nil
}

// probeExisting tries one instance secret and one provider key already in the database.
func probeExisting(ctx context.Context, st store.Store, v *vault.Vault) (sealed, opens bool, err error) {
	rows, err := st.ListSecrets(ctx, ScopeInstance, 0)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, false, err
	}
	for _, r := range rows {
		if len(r.Ciphertext) == 0 {
			continue
		}
		_, oerr := v.Open(r.Ciphertext, aad(ScopeInstance, 0, r.Name))
		return true, oerr == nil, nil
	}
	ps, err := st.ListProviders(ctx)
	if err != nil {
		return false, false, err
	}
	for _, p := range ps {
		if len(p.APIKeyEnc) == 0 {
			continue
		}
		_, oerr := v.Open(p.APIKeyEnc, "provider:"+p.Name)
		return true, oerr == nil, nil
	}
	return false, false, nil
}
