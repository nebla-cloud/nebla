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

package apps

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"
)

const (
	maxList    = 1 << 20
	listSchema = 1
	// ListKind marks an app list; the signing keys are shared with the OS list, so neither may pass as the other.
	ListKind = "apps"
	// builtinSerial is the publish time of the built-in apps; an online list must be newer to be used.
	builtinSerial = 1798565000
)

// List is a published list of apps.
type List struct {
	Serial      int64
	PublishedAt time.Time
	Entries     []App
	Skipped     []error // entries this build can't use
	// skipped is whether each entry this build can't use is retired, by key.
	skipped map[string]bool
}

type rawList struct {
	Kind        string            `json:"kind"`
	Schema      int               `json:"schema"`
	Serial      int64             `json:"serial"`
	PublishedAt time.Time         `json:"published_at"`
	Entries     []json.RawMessage `json:"entries"`
}

// ParseList reads an app list, skipping the entries this build can't use.
func ParseList(b []byte) (List, error) {
	if len(b) > maxList {
		return List{}, errors.New("apps: list too large")
	}
	var raw rawList
	if err := json.Unmarshal(b, &raw); err != nil {
		return List{}, fmt.Errorf("apps: list: %w", err)
	}
	if raw.Kind != ListKind {
		return List{}, fmt.Errorf("apps: list kind is %q, not %q", raw.Kind, ListKind)
	}
	if raw.Schema != listSchema {
		return List{}, fmt.Errorf("apps: unsupported list schema %d", raw.Schema)
	}
	if raw.Serial <= 0 || len(raw.Entries) == 0 {
		return List{}, errors.New("apps: list needs a positive serial and entries")
	}
	l := List{Serial: raw.Serial, PublishedAt: raw.PublishedAt, skipped: map[string]bool{}}
	seen := map[string]bool{}
	for i, msg := range raw.Entries {
		var a App
		err := json.Unmarshal(msg, &a)
		if err == nil {
			err = a.Validate()
		}
		if err == nil && seen[a.Key] {
			err = errors.New("duplicate key")
		}
		if err != nil {
			l.Skipped = append(l.Skipped, fmt.Errorf("apps: entry %d %q: %w", i, a.Key, err))
			if !seen[a.Key] {
				l.skipped[a.Key] = a.Retired
			}
		} else {
			l.Entries = append(l.Entries, a)
		}
		seen[a.Key] = true
	}
	return l, nil
}

// Pack writes list as an unstamped app list.
func Pack(list []App) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(struct {
		Kind        string    `json:"kind"`
		Schema      int       `json:"schema"`
		Serial      int64     `json:"serial"`
		PublishedAt time.Time `json:"published_at"`
		Entries     []App     `json:"entries"`
	}{ListKind, listSchema, 1, time.Unix(1, 0).UTC(), list})
	return buf.Bytes(), err
}

// CheckSuccessor reports every key of old that next deleted; an app is retired instead.
func CheckSuccessor(old, next List) error {
	has := func(l List, key string) bool {
		_, skipped := l.skipped[key]
		return skipped || slices.ContainsFunc(l.Entries, func(a App) bool { return a.Key == key })
	}
	var errs []error
	for _, a := range old.Entries {
		if !has(next, a.Key) {
			errs = append(errs, fmt.Errorf("apps: entry %q was deleted; set retired instead", a.Key))
		}
	}
	return errors.Join(errs...)
}

// Over returns l's apps. A built-in app stands in for an entry this build can't use, unless l retired it.
func (l List) Over(builtin []App) []App {
	out := slices.Clone(l.Entries)
	for _, a := range builtin {
		if retired, ok := l.skipped[a.Key]; ok && !retired && !slices.ContainsFunc(out, func(b App) bool { return b.Key == a.Key }) {
			out = append(out, a)
		}
	}
	return out
}

// Load reads every <key>.json in dir, each with its script in <key>.sh.
func Load(dir fs.FS) ([]App, error) {
	names, err := fs.Glob(dir, "*.json")
	if err != nil {
		return nil, err
	}
	var out []App
	for _, name := range names {
		key := strings.TrimSuffix(name, ".json")
		meta, err := fs.ReadFile(dir, name)
		if err != nil {
			return nil, err
		}
		script, err := fs.ReadFile(dir, key+".sh")
		if err != nil {
			return nil, err
		}
		a := App{Key: key}
		dec := json.NewDecoder(bytes.NewReader(meta))
		dec.DisallowUnknownFields()
		if err = dec.Decode(&a); err == nil && (a.Key != key || a.Script != "") {
			err = errors.New("key and script come from the file names")
		}
		if err == nil {
			a.Script = string(script)
			err = a.Validate()
		}
		if err != nil {
			return nil, fmt.Errorf("apps: %s: %w", key, err)
		}
		out = append(out, a)
	}
	return out, nil
}
