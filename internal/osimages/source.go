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
	"slices"
	"time"
	"unicode/utf8"

	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/catalogbuild"
	"github.com/nebla-cloud/nebla/internal/settings"
)

const (
	KeyOnline = settings.KeyOSCatalogOnline
	keyList   = "os_catalog_list"  // JSON savedList
	keyApps   = "app_catalog_list" // JSON savedList
	keyCheck  = "os_catalog_check" // JSON checkState
	ListURL   = "https://catalog.nebla.dev/v1/os.json"
	// maxAhead is how far past the clock a serial, a publish time in Unix seconds, may be.
	maxAhead = 24 * time.Hour
)

// The errors saveList returns for a bad list, as opposed to failing to store a good one.
var (
	errBadList   = errors.New("osimages: unusable list")
	errListAhead = errors.New("osimages: list serial is ahead of the clock")
	errOldKey    = errors.New("osimages: list is signed with a replaced key")
)

type savedList struct {
	List string `json:"list"`
	Sig  string `json:"sig"`
}

type checkState struct {
	CheckedAt *time.Time `json:"checked_at"`
	Error     string     `json:"error"`
}

// Source says which OS list is in use and how the last check went.
type Source struct {
	Online, BuiltIn, Checking bool // Online is the setting, BuiltIn says which list is in use
	Serial                    int64
	PublishedAt               time.Time
	CheckedAt                 *time.Time
	Error                     string
}

// saved reads the saved list; one that is unset, unsigned or unreadable gives ok false.
func (s *Service) saved(ctx context.Context, st *settings.Store) (l List, ok bool, err error) {
	v, ok, err := st.Lookup(ctx, keyList)
	if err != nil || !ok {
		return List{}, false, err
	}
	var sl savedList
	err = json.Unmarshal([]byte(v), &sl)
	rank := 0
	if err == nil {
		rank, err = signer(s.o.Keys, []byte(sl.List), sl.Sig)
	}
	if err == nil {
		l, err = ParseList([]byte(sl.List))
	}
	if err != nil {
		s.o.Logger.Warn("ignoring the saved OS list", "err", err)
		return List{}, false, nil
	}
	l.rank = rank
	return l, true, nil
}

// current returns the list in use, and whether it is the built-in one.
func (s *Service) current(ctx context.Context) (l List, builtIn, online bool, err error) {
	st := settings.New(s.o.Ent)
	online, err = settings.OSCatalogOnline(ctx, st)
	if err != nil {
		return List{}, false, false, err
	}
	saved, ok, err := s.saved(ctx, st)
	if err != nil {
		return List{}, false, false, err
	}
	use := ok && online && saved.Serial > s.builtin.Serial
	l = s.builtin
	// Entries to add for keys l lacks; the first of a key wins.
	var extra []Entry
	switch {
	case use:
		// Built-in entries the saved list can't provide stay available, retired if it says so.
		l, extra = saved, slices.Clone(s.builtin.Entries)
		for i := range extra {
			extra[i].Retired = extra[i].Retired || saved.skipped[extra[i].Key].retired
		}
		extra = append(extra, saved.unusable()...)
	case ok:
		// The built-in list wins, but saved entries with builds must not vanish from under them.
		if extra, err = s.withRows(ctx, append(slices.Clip(saved.Entries), saved.unusable()...)); err != nil {
			return List{}, false, false, err
		}
	}
	l.Entries = slices.Clip(l.Entries)
	for _, e := range extra {
		if _, have := Lookup(l.Entries, e.Key); !have {
			l.Entries = append(l.Entries, e)
		}
	}
	return l, !use, online, nil
}

// withDropped adds a retired entry for each key with build rows that no list has,
// as after a list signed with a later key dropped it, so its templates can be removed.
func (s *Service) withDropped(ctx context.Context, entries []Entry) ([]Entry, error) {
	keys, err := s.rowKeys(ctx)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if _, have := Lookup(entries, key); !have {
			entries = append(entries, Entry{Key: key, Description: key, Retired: true})
		}
	}
	return entries, nil
}

// rowKeys returns the keys that have build rows.
func (s *Service) rowKeys(ctx context.Context) ([]string, error) {
	return s.o.Ent.CatalogBuild.Query().Unique(true).Select(catalogbuild.FieldCatalogKey).Strings(ctx)
}

// unusable stands in for the skipped entries as retired ones, so cleanup still knows their format.
func (l List) unusable() []Entry {
	var out []Entry
	for key, e := range l.skipped {
		if catalog.ImageNameRE.MatchString(key) && validFormat(e.format) {
			out = append(out, Entry{Key: key, Format: e.format, Description: key, Retired: true})
		}
	}
	return out
}

// withRows returns the entries that have build rows.
func (s *Service) withRows(ctx context.Context, entries []Entry) ([]Entry, error) {
	keys, err := s.rowKeys(ctx)
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, e := range entries {
		if slices.Contains(keys, e.Key) {
			out = append(out, e)
		}
	}
	return out, nil
}

// entries returns the entries in use, retired ones included.
func (s *Service) entries(ctx context.Context) ([]Entry, error) {
	l, _, _, err := s.current(ctx)
	if err != nil {
		return nil, err
	}
	return s.withDropped(ctx, l.Entries)
}

// Source reports the list in use and the last check.
func (s *Service) Source(ctx context.Context) (Source, error) {
	l, builtIn, online, err := s.current(ctx)
	if err != nil {
		return Source{}, err
	}
	return s.source(ctx, l, builtIn, online)
}

// ListWithSource is List and Source from one reading of the list, so the two agree.
func (s *Service) ListWithSource(ctx context.Context) ([]EntryState, Source, error) {
	l, builtIn, online, err := s.current(ctx)
	if err != nil {
		return nil, Source{}, err
	}
	all, err := s.withDropped(ctx, l.Entries)
	if err != nil {
		return nil, Source{}, err
	}
	entries, err := s.states(ctx, all)
	if err != nil {
		return nil, Source{}, err
	}
	src, err := s.source(ctx, l, builtIn, online)
	if err != nil {
		return nil, Source{}, err
	}
	return entries, src, nil
}

// source describes l, the list in use, with the last check.
func (s *Service) source(ctx context.Context, l List, builtIn, online bool) (Source, error) {
	var err error
	out := Source{Online: online, BuiltIn: builtIn, Serial: l.Serial, PublishedAt: l.PublishedAt}
	if out.Checking, err = s.checking(ctx); err != nil {
		return Source{}, err
	}
	v, ok, err := settings.New(s.o.Ent).Lookup(ctx, keyCheck)
	if err != nil || !ok {
		return out, err
	}
	var c checkState
	if err := json.Unmarshal([]byte(v), &c); err != nil {
		s.o.Logger.Warn("ignoring the OS list check state", "err", err)
		return out, nil
	}
	out.CheckedAt, out.Error = c.CheckedAt, c.Error
	return out, nil
}

// saveList stores a downloaded list; saved is false, with no error, when its serial isn't high enough.
// A list signed with a later key than the saved one replaces it whatever its serial and keys.
func (s *Service) saveList(ctx context.Context, body []byte, sig string) (saved bool, err error) {
	rank, err := signer(s.o.Keys, body, sig)
	if err != nil {
		return false, err
	}
	// Stored as a JSON string, which would alter other bytes and break the signature.
	if !utf8.Valid(body) {
		return false, fmt.Errorf("%w: not UTF-8", errBadList)
	}
	next, err := ParseList(body)
	if err != nil {
		return false, fmt.Errorf("%w: %w", errBadList, err)
	}
	v, err := json.Marshal(savedList{List: string(body), Sig: sig})
	if err != nil {
		return false, err
	}
	err = db.WithTx(ctx, s.o.SQL, func(tx *sql.Tx, etx *ent.Client) error {
		// Another panel process must not write between the serial check and the write.
		if _, err := tx.ExecContext(ctx, `select pg_advisory_xact_lock(hashtext($1))`, keyList); err != nil {
			return err
		}
		st := settings.New(etx)
		old, ok, err := s.saved(ctx, st)
		if err != nil {
			return err
		}
		if next.Serial <= s.builtin.Serial {
			return nil
		}
		if ok && rank < old.rank {
			return errOldKey
		}
		follows := ok && rank == old.rank
		if follows && next.Serial <= old.Serial {
			return nil
		}
		if next.Serial > s.o.Now().Add(maxAhead).Unix() {
			return fmt.Errorf("%w: %d", errListAhead, next.Serial)
		}
		// Cleanup needs every key and its format, so neither may go away.
		if err := CheckSuccessor(s.builtin, next); err != nil {
			return fmt.Errorf("%w: %w", errBadList, err)
		}
		if follows {
			if err := CheckSuccessor(old, next); err != nil {
				return fmt.Errorf("%w: %w", errBadList, err)
			}
		}
		saved = true
		return st.SetString(ctx, keyList, string(v))
	})
	if err != nil {
		return false, err
	}
	if saved && len(next.Skipped) > 0 {
		s.o.Logger.Warn("the OS list has entries this version can't use", "serial", next.Serial, "err", errors.Join(next.Skipped...))
	}
	return saved, nil
}
