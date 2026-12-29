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

package osimages

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/nebla-cloud/nebla/internal/apps"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/settings"
)

// appsURL is where the app list is: beside the OS list.
func (s *Service) appsURL() string { return strings.TrimSuffix(s.o.ListURL, "os.json") + "apps.json" }

// savedApps reads the saved app list and the index of the key that signed it; an unusable one gives ok false.
func (s *Service) savedApps(ctx context.Context, st *settings.Store) (l apps.List, rank int, ok bool, err error) {
	v, ok, err := st.Lookup(ctx, keyApps)
	if err != nil || !ok {
		return apps.List{}, 0, false, err
	}
	var sl savedList
	if err = json.Unmarshal([]byte(v), &sl); err == nil {
		rank, err = signer(s.o.Keys, []byte(sl.List), sl.Sig)
	}
	if err == nil {
		l, err = apps.ParseList([]byte(sl.List))
	}
	if err != nil {
		s.o.Logger.Warn("ignoring the saved app list", "err", err)
		return apps.List{}, 0, false, nil
	}
	return l, rank, true, nil
}

// Apps returns the apps in use, retired ones included: the saved list's if it is allowed and newer, else the built-in ones.
func (s *Service) Apps(ctx context.Context) ([]apps.App, error) {
	st := settings.New(s.o.Ent)
	online, err := settings.OSCatalogOnline(ctx, st)
	if err != nil || !online {
		return apps.Builtin(), err
	}
	l, _, ok, err := s.savedApps(ctx, st)
	if err != nil || !ok || l.Serial <= apps.BuiltinSerial() {
		return apps.Builtin(), err
	}
	return l.Over(apps.Builtin()), nil
}

// saveApps stores a downloaded app list by saveList's rules. Servers keep a copy of their app, so entries may go away.
func (s *Service) saveApps(ctx context.Context, body []byte, sig string) (saved bool, err error) {
	rank, err := signer(s.o.Keys, body, sig)
	if err != nil {
		return false, err
	}
	if !utf8.Valid(body) {
		return false, fmt.Errorf("%w: not UTF-8", errBadList)
	}
	next, err := apps.ParseList(body)
	if err != nil {
		return false, fmt.Errorf("%w: %w", errBadList, err)
	}
	v, err := json.Marshal(savedList{List: string(body), Sig: sig})
	if err != nil {
		return false, err
	}
	err = db.WithTx(ctx, s.o.SQL, func(tx *sql.Tx, etx *ent.Client) error {
		// Another panel process must not write between the serial check and the write.
		if _, err := tx.ExecContext(ctx, `select pg_advisory_xact_lock(hashtext($1))`, keyApps); err != nil {
			return err
		}
		st := settings.New(etx)
		old, oldRank, ok, err := s.savedApps(ctx, st)
		switch {
		case err != nil:
			return err
		case next.Serial <= apps.BuiltinSerial():
			return nil
		case ok && rank < oldRank:
			return errOldKey
		case ok && rank == oldRank && next.Serial <= old.Serial:
			return nil
		case next.Serial > s.o.Now().Add(maxAhead).Unix():
			return fmt.Errorf("%w: %d", errListAhead, next.Serial)
		}
		saved = true
		return st.SetString(ctx, keyApps, string(v))
	})
	if err != nil {
		return false, err
	}
	if saved && len(next.Skipped) > 0 {
		s.o.Logger.Warn("the app list has entries this version can't use", "serial", next.Serial, "err", errors.Join(next.Skipped...))
	}
	return saved, nil
}
