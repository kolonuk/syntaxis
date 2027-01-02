// SPDX-License-Identifier: GPL-2.0-or-later

package store

import (
	"context"
	"database/sql"
	"fmt"
)

// Kinds of sealed value (see Sealed).
const (
	SealedSecret   = "secret"
	SealedTOTP     = "totp"
	SealedProvider = "provider"
	SealedShare    = "share"
	SealedSetting  = "setting"
)

// Sealed is one value in the database that is encrypted with the master key, and what names it.
type Sealed struct {
	Kind  string
	Scope string // a secret's scope, or an account's kind
	Owner int64  // a secret's owner, or an account's id
	Name  string // a secret's, provider's or setting's name, or a share's id
	Value []byte
}

// sealedSources says where every sealed value is. A new column that holds one must be added here, or
// rotating the master key would leave it unreadable; TestEverySealedColumnIsResealed checks the
// schema for columns this list does not know.
var sealedSources = []struct {
	kind, query, update string
}{
	{SealedSecret, `SELECT id,scope,owner_id,name,ciphertext FROM secrets`, `UPDATE secrets SET ciphertext=? WHERE id=?`},
	{SealedTOTP, `SELECT id,'admin',id,'',totp_secret FROM admins`, `UPDATE admins SET totp_secret=? WHERE id=?`},
	{SealedTOTP, `SELECT id,'user',id,'',totp_secret FROM users`, `UPDATE users SET totp_secret=? WHERE id=?`},
	{SealedProvider, `SELECT id,'',owner_id,name,api_key_enc FROM providers`, `UPDATE providers SET api_key_enc=? WHERE id=?`},
	{SealedShare, `SELECT id,'',user_id,id,token_enc FROM shares`, `UPDATE shares SET token_enc=? WHERE id=?`},
}

// Reseal passes every sealed value through fn and stores what it returns, in one transaction: either
// all of them change or none do. fn returns nil to leave a value as it is, and an error to stop and
// change nothing. settings names the settings that hold a sealed value (as text; fn sees the text).
func (s *SQLite) Reseal(ctx context.Context, settings []string, fn func(Sealed) ([]byte, error)) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, src := range sealedSources {
		type row struct {
			id any
			v  Sealed
		}
		var rows []row
		rs, err := tx.QueryContext(ctx, src.query)
		if err != nil {
			return err
		}
		for rs.Next() {
			r := row{v: Sealed{Kind: src.kind}}
			if err := rs.Scan(&r.id, &r.v.Scope, &r.v.Owner, &r.v.Name, &r.v.Value); err != nil {
				_ = rs.Close()
				return err
			}
			if len(r.v.Value) > 0 {
				rows = append(rows, r)
			}
		}
		if err := rs.Close(); err != nil {
			return err
		}
		if err := rs.Err(); err != nil {
			return err
		}
		for _, r := range rows {
			next, err := fn(r.v)
			if err != nil {
				return err
			}
			if next == nil {
				continue
			}
			if _, err := tx.ExecContext(ctx, src.update, next, r.id); err != nil {
				return fmt.Errorf("%s: %w", src.kind, err)
			}
		}
	}
	for _, name := range settings {
		var v string
		switch err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, name).Scan(&v); {
		case err == sql.ErrNoRows:
			continue
		case err != nil:
			return err
		}
		next, err := fn(Sealed{Kind: SealedSetting, Name: name, Value: []byte(v)})
		if err != nil {
			return err
		}
		if next != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE settings SET value=? WHERE key=?`, string(next), name); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}
