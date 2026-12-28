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

// Command nebla-oscatalog checks, stamps and signs the OS list that panels download.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nebla-cloud/nebla/internal/osimages"
)

const (
	keyEnv = "NEBLA_CATALOG_KEY"
	// maxSkew is how far from the clock the serial of a list being signed may be.
	maxSkew = 24 * time.Hour
	usage   = `usage:
  nebla-oscatalog validate [-against <file>] <os.json>
  nebla-oscatalog resolve <os.json>
  nebla-oscatalog stamp <os.json> <out.json>
  nebla-oscatalog sign <os.json> <out.sig>    (base64 private key from NEBLA_CATALOG_KEY)
  nebla-oscatalog verify -key <base64 public key> <os.json> <sig>
  nebla-oscatalog keygen <private-file>
`
)

// httpClient is what resolve reaches the distros with; tests replace it.
var httpClient = &http.Client{}

var errUsage = errors.New("usage")

func main() { os.Exit(run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr)) }

func run(args []string, env func(string) string, out, errOut io.Writer) int {
	err := command(args, env, out)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errUsage):
		_, _ = fmt.Fprint(errOut, usage)
	default:
		_, _ = fmt.Fprintln(errOut, err)
	}
	return 1
}

func command(args []string, env func(string) string, out io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	name := args[0]
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	// Flag errors echo the argument, which could be a pasted key.
	fs.SetOutput(io.Discard)
	var against, pub string
	switch name {
	case "validate":
		fs.Func("against", "the list this one replaces", func(v string) error {
			// An unset variable must not turn the comparison off.
			if v == "" {
				return errUsage
			}
			against = v
			return nil
		})
	case "verify":
		fs.StringVar(&pub, "key", "", "base64 public key")
	}
	if fs.Parse(args[1:]) != nil {
		return errUsage
	}
	a := fs.Args()
	switch {
	case name == "validate" && len(a) == 1:
		return validate(a[0], against)
	case name == "resolve" && len(a) == 1:
		return resolve(a[0], out)
	case name == "stamp" && len(a) == 2:
		return stamp(a[0], a[1])
	case name == "sign" && len(a) == 2:
		return sign(a[0], a[1], env(keyEnv))
	case name == "verify" && len(a) == 2 && pub != "":
		return verify(pub, a[0], a[1])
	case name == "keygen" && len(a) == 1:
		return keygen(a[0], out)
	}
	return errUsage
}

func load(path string) (osimages.List, []byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return osimages.List{}, nil, err
	}
	// Panels refuse other bytes, which the JSON decoder would silently replace.
	if !utf8.Valid(b) {
		return osimages.List{}, nil, fmt.Errorf("%s: not UTF-8", path)
	}
	l, err := osimages.ParseList(b)
	if err != nil {
		return osimages.List{}, nil, fmt.Errorf("%s: %w", path, err)
	}
	return l, b, nil
}

// check reports everything that makes a parsed list unfit to publish.
func check(l osimages.List) error {
	errs := l.Skipped
	for _, e := range l.Entries {
		if !e.Retired {
			return errors.Join(errs...)
		}
	}
	return errors.Join(append(errs, errors.New("list has no active entry"))...)
}

func validate(path, against string) error {
	l, _, err := load(path)
	if err != nil {
		return err
	}
	err = check(l)
	if against != "" {
		old, _, oldErr := load(against)
		if oldErr != nil {
			return errors.Join(err, oldErr)
		}
		err = errors.Join(err, osimages.CheckSuccessor(old, l))
	}
	return err
}

func resolve(path string, out io.Writer) error {
	l, _, err := load(path)
	if err != nil {
		return err
	}
	errs := l.Skipped
	for _, e := range l.Entries {
		if e.Retired {
			continue
		}
		r, err := osimages.Resolve(context.Background(), httpClient, e)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if _, err := fmt.Fprintln(out, e.Key, r.File, r.Checksum); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

// stamp sets the publish time, keeping every other field, known to this build or not.
func stamp(in, out string) error {
	b, err := os.ReadFile(in)
	if err != nil {
		return err
	}
	if !utf8.Valid(b) {
		return fmt.Errorf("%s: not UTF-8", in)
	}
	var list map[string]json.RawMessage
	if err := json.Unmarshal(b, &list); err != nil {
		return fmt.Errorf("%s: %w", in, err)
	}
	if list == nil {
		return fmt.Errorf("%s: not a JSON object", in)
	}
	now := time.Now().UTC().Truncate(time.Second)
	list["serial"] = json.RawMessage(strconv.FormatInt(now.Unix(), 10))
	list["published_at"] = json.RawMessage(strconv.Quote(now.Format(time.RFC3339)))
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(list); err != nil {
		return err
	}
	return os.WriteFile(out, buf.Bytes(), 0o644)
}

func decodeKey(s string, size int) ([]byte, bool) {
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	return k, err == nil && len(k) == size
}

func sign(path, out, key string) error {
	priv, ok := decodeKey(key, ed25519.PrivateKeySize)
	if !ok {
		return fmt.Errorf("%s must be the base64 of a %d-byte Ed25519 private key", keyEnv, ed25519.PrivateKeySize)
	}
	l, b, err := load(path)
	if err != nil {
		return err
	}
	if err := check(l); err != nil {
		return err
	}
	now := time.Now()
	if l.Serial < now.Add(-maxSkew).Unix() || l.Serial > now.Add(maxSkew).Unix() {
		return fmt.Errorf("serial %d is more than %v from now; stamp the list first", l.Serial, maxSkew)
	}
	sig := osimages.Sign(priv, b)
	// A key whose halves don't match signs without complaint, and panels would refuse the list.
	if osimages.Verify([]ed25519.PublicKey{ed25519.PrivateKey(priv).Public().(ed25519.PublicKey)}, b, sig) != nil {
		return fmt.Errorf("%s is damaged: its signature does not verify with its own public key", keyEnv)
	}
	return os.WriteFile(out, []byte(sig+"\n"), 0o644)
}

func verify(pub, path, sigPath string) error {
	key, ok := decodeKey(pub, ed25519.PublicKeySize)
	if !ok {
		return fmt.Errorf("-key must be the base64 of a %d-byte Ed25519 public key", ed25519.PublicKeySize)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(sigPath)
	if err != nil {
		return err
	}
	return osimages.Verify([]ed25519.PublicKey{key}, b, strings.TrimSpace(string(sig)))
}

func keygen(path string, out io.Writer) (err error) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return err
	}
	// O_EXCL fails on an existing file, so a key is never overwritten.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(base64.StdEncoding.EncodeToString(priv) + "\n")
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.Join(err, os.Remove(path))
	}
	_, err = fmt.Fprintln(out, base64.StdEncoding.EncodeToString(pub))
	return err
}
