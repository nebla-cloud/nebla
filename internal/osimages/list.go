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
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/catalog"
)

const (
	maxList    = 1 << 20
	listSchema = 1
	maxOSField = 32  // catalog's limit for os_flavor and os_version
	maxText    = 500 // catalog's limit for an image description
)

var cpuRe = regexp.MustCompile(`^[A-Za-z0-9._-]*$`)

var vmNameRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// vmName is the name of key's template VM.
func vmName(key string) string { return "nebla-" + key }

//go:embed catalog/os.json
var builtin []byte

type Entry struct {
	Key, System, Summary, Description, OSFlavor, OSVersion string
	EOL                                                    *time.Time // date only, UTC
	Retired                                                bool
	Dirs                                                   []string
	ChecksumName                                           string
	ChecksumFile, File                                     *regexp.Regexp
	Algorithm, Format, CPU                                 string
}

type List struct {
	Serial      int64
	PublishedAt time.Time
	Entries     []Entry
	Skipped     []error // entries this build can't use
	rank        int     // index of the key that signed a saved list
	// What is kept of each skipped key, so its format and retirement aren't lost.
	skipped map[string]skippedEntry
}

type skippedEntry struct {
	format  string
	retired bool
}

type rawEntry struct {
	Key          string   `json:"key"`
	System       string   `json:"system"`
	Summary      string   `json:"summary"`
	Description  string   `json:"description"`
	OSFlavor     string   `json:"os_flavor"`
	OSVersion    string   `json:"os_version"`
	EOL          string   `json:"eol"`
	Retired      bool     `json:"retired"`
	Dirs         []string `json:"dirs"`
	ChecksumName string   `json:"checksum_name"`
	ChecksumFile string   `json:"checksum_file"`
	File         string   `json:"file"`
	Algorithm    string   `json:"algorithm"`
	Format       string   `json:"format"`
	CPU          string   `json:"cpu"`
}

// ParseList reads a catalog list, skipping the entries this build can't use.
func ParseList(b []byte) (List, error) {
	if len(b) > maxList {
		return List{}, errors.New("osimages: list too large")
	}
	var raw struct {
		Kind        string            `json:"kind"` // only other lists signed with the same keys have one
		Schema      int               `json:"schema"`
		Serial      int64             `json:"serial"`
		PublishedAt time.Time         `json:"published_at"`
		Entries     []json.RawMessage `json:"entries"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return List{}, fmt.Errorf("osimages: list: %w", err)
	}
	if raw.Kind != "" {
		return List{}, fmt.Errorf("osimages: this is a list of %q", raw.Kind)
	}
	if raw.Schema != listSchema {
		return List{}, fmt.Errorf("osimages: unsupported list schema %d", raw.Schema)
	}
	if raw.Serial <= 0 || len(raw.Entries) == 0 {
		return List{}, errors.New("osimages: list needs a positive serial and entries")
	}
	l := List{Serial: raw.Serial, PublishedAt: raw.PublishedAt, skipped: map[string]skippedEntry{}}
	seen := map[string]bool{}
	for i, msg := range raw.Entries {
		var r rawEntry
		err := json.Unmarshal(msg, &r)
		var e Entry
		if err == nil {
			e, err = r.entry()
		}
		if err == nil && seen[r.Key] {
			err = errors.New("duplicate key")
		}
		if err != nil {
			l.Skipped = append(l.Skipped, fmt.Errorf("osimages: entry %d %q: %w", i, r.Key, err))
			if r.Key != "" && !seen[r.Key] {
				l.skipped[r.Key] = skippedEntry{r.Format, r.Retired}
			}
		} else {
			l.Entries = append(l.Entries, e)
		}
		seen[r.Key] = true
	}
	return l, nil
}

func (r rawEntry) entry() (Entry, error) {
	e := Entry{Key: r.Key, System: r.System, Summary: r.Summary, Description: r.Description, OSFlavor: r.OSFlavor, OSVersion: r.OSVersion,
		Retired: r.Retired, Dirs: r.Dirs, ChecksumName: r.ChecksumName, Algorithm: r.Algorithm, Format: r.Format, CPU: r.CPU}
	if !catalog.ImageNameRE.MatchString(r.Key) {
		return Entry{}, errors.New("bad key")
	}
	if n := vmName(r.Key); len(n) > 63 || !vmNameRe.MatchString(n) {
		return Entry{}, fmt.Errorf("key makes %q, which is not a valid Proxmox VM name", n)
	}
	for _, v := range []string{r.System, r.Summary, r.Description} {
		if len(v) > maxText {
			return Entry{}, fmt.Errorf("system, summary and description must be at most %d characters", maxText)
		}
	}
	for _, v := range []string{r.OSFlavor, r.OSVersion} {
		if v = strings.TrimSpace(v); v == "" || len(v) > maxOSField {
			return Entry{}, fmt.Errorf("os_flavor and os_version must be 1-%d characters", maxOSField)
		}
	}
	if strings.TrimSpace(r.System) == "" || strings.TrimSpace(r.Description) == "" {
		return Entry{}, errors.New("system and description are required")
	}
	if !cpuRe.MatchString(r.CPU) {
		return Entry{}, fmt.Errorf("bad cpu %q", r.CPU)
	}
	if r.EOL != "" {
		t, err := time.Parse(time.DateOnly, r.EOL)
		if err != nil {
			return Entry{}, errors.New("bad eol date")
		}
		e.EOL = &t
	}
	if len(r.Dirs) == 0 {
		return Entry{}, errors.New("no dirs")
	}
	for _, d := range r.Dirs {
		u, err := url.Parse(d)
		if err != nil || u.Scheme != "https" || u.Host == "" || !strings.HasSuffix(d, "/") ||
			u.User != nil || strings.ContainsAny(d, "?#") {
			return Entry{}, fmt.Errorf("dir %q must be a plain https URL ending in /", d)
		}
	}
	if (r.ChecksumName == "") == (r.ChecksumFile == "") {
		return Entry{}, errors.New("set exactly one of checksum_name and checksum_file")
	}
	if r.ChecksumName != "" && !plainName(r.ChecksumName) {
		return Entry{}, errors.New("checksum_name must be a file name")
	}
	var err error
	if r.ChecksumFile != "" {
		if e.ChecksumFile, err = anchored(r.ChecksumFile); err != nil {
			return Entry{}, fmt.Errorf("checksum_file: %w", err)
		}
	}
	if e.File, err = anchored(r.File); err != nil {
		return Entry{}, fmt.Errorf("file: %w", err)
	}
	if hashLen[r.Algorithm] == 0 {
		return Entry{}, fmt.Errorf("unsupported algorithm %q", r.Algorithm)
	}
	if !validFormat(r.Format) {
		return Entry{}, fmt.Errorf("unsupported format %q", r.Format)
	}
	return e, nil
}

func validFormat(f string) bool { return f == "qcow2" || f == "raw" }

func anchored(pattern string) (*regexp.Regexp, error) {
	if !strings.HasPrefix(pattern, "^") || !strings.HasSuffix(pattern, "$") {
		return nil, errors.New("pattern must start with ^ and end with $")
	}
	// Compile it alone first, so it can't close the group that forces a whole-name match.
	if _, err := regexp.Compile(pattern); err != nil {
		return nil, err
	}
	return regexp.Compile("^(?:" + pattern + ")$")
}

func (l List) formats() map[string]string {
	m := map[string]string{}
	for k, e := range l.skipped {
		m[k] = e.format
	}
	for _, e := range l.Entries {
		m[e.Key] = e.Format
	}
	return m
}

// CheckSuccessor reports every key of old that next deleted or gave another format.
func CheckSuccessor(old, next List) error {
	had, have := old.formats(), next.formats()
	var errs []error
	for _, key := range slices.Sorted(maps.Keys(had)) {
		got, ok := have[key]
		switch {
		case !ok:
			errs = append(errs, fmt.Errorf("osimages: entry %q was deleted", key))
		case got != had[key]:
			errs = append(errs, fmt.Errorf("osimages: entry %q changed format from %q to %q", key, had[key], got))
		}
	}
	return errors.Join(errs...)
}

// Builtin returns a fresh copy of the list compiled into this build.
func Builtin() List {
	l, err := ParseList(builtin)
	if err == nil {
		err = errors.Join(l.Skipped...)
	}
	if err != nil {
		panic(err)
	}
	return l
}
