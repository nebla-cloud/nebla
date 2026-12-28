// Copyright (C) 2026 The Nebla contributors
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

// Package settings stores admin-editable key/value settings.
package settings

import (
	"context"
	"strconv"

	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/setting"
	"github.com/nebla-cloud/nebla/internal/fetch"
)

type Store struct{ db *ent.Client }

func New(db *ent.Client) *Store { return &Store{db: db} }

// InTx runs fn in a transaction, with a store that reads and writes through it.
func (s *Store) InTx(ctx context.Context, fn func(st *Store, tx *ent.Client) error) error {
	return db.InTx(ctx, s.db, func(tx *ent.Client) error { return fn(New(tx), tx) })
}

// Bool implements ext.SettingsReader.
func (s *Store) Bool(ctx context.Context, key string, def bool) bool {
	row, err := s.db.Setting.Get(ctx, key)
	if err != nil {
		return def
	}
	b, err := strconv.ParseBool(row.Value)
	if err != nil {
		return def
	}
	return b
}

func (s *Store) SetBool(ctx context.Context, key string, v bool) error {
	return s.db.Setting.Create().SetID(key).SetValue(strconv.FormatBool(v)).
		OnConflictColumns(setting.FieldID).UpdateValue().Exec(ctx)
}

// String returns the stored string value, or def when the key is unset.
func (s *Store) String(ctx context.Context, key, def string) string {
	row, err := s.db.Setting.Get(ctx, key)
	if err != nil {
		return def
	}
	return row.Value
}

func (s *Store) SetString(ctx context.Context, key, v string) error {
	return s.db.Setting.Create().SetID(key).SetValue(v).
		OnConflictColumns(setting.FieldID).UpdateValue().Exec(ctx)
}

// Lookup returns the stored value; ok is false when the key is unset. Only a
// database failure is an error.
func (s *Store) Lookup(ctx context.Context, key string) (value string, ok bool, err error) {
	row, err := s.db.Setting.Get(ctx, key)
	if ent.IsNotFound(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return row.Value, true, nil
}

// Delete removes key; a key that is not set is not an error.
func (s *Store) Delete(ctx context.Context, key string) error {
	_, err := s.db.Setting.Delete().Where(setting.ID(key)).Exec(ctx)
	return err
}

// KeyImageImports is the admin setting that controls which URLs image imports may fetch.
const KeyImageImports = "image_imports"

// ImageImports returns the image import mode, defaulting to fetch.ModePublic when
// the setting is missing or holds an unknown value.
func ImageImports(ctx context.Context, s *Store) fetch.Mode {
	if m, ok := fetch.ParseMode(s.String(ctx, KeyImageImports, "")); ok {
		return m
	}
	return fetch.ModePublic
}

// KeyOSCatalogOnline is the admin setting that lets Nebla download newer OS lists.
const KeyOSCatalogOnline = "os_catalog_online" // bool, default true

// OSCatalogOnline reads KeyOSCatalogOnline; a missing or unreadable value means true.
func OSCatalogOnline(ctx context.Context, s *Store) (bool, error) {
	v, ok, err := s.Lookup(ctx, KeyOSCatalogOnline)
	if err != nil {
		return false, err
	}
	if b, perr := strconv.ParseBool(v); ok && perr == nil {
		return b, nil
	}
	return true, nil
}
