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

package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const (
	// KeyRequireTwoFactor holds the TwoFactorRule.
	KeyRequireTwoFactor = "require_two_factor"
	// KeySignupDomains holds a JSON array of the domains new accounts may use.
	KeySignupDomains = "signup_domains"

	// MaxSignupDomains caps the domain list.
	MaxSignupDomains = 100
)

// TwoFactorRule says whose password sessions need an authenticator app.
type TwoFactorRule string

const (
	TwoFactorOff      TwoFactorRule = "off"
	TwoFactorAdmins   TwoFactorRule = "admins"
	TwoFactorEveryone TwoFactorRule = "everyone"
)

// ParseTwoFactorRule returns the rule named v.
func ParseTwoFactorRule(v string) (TwoFactorRule, bool) {
	r := TwoFactorRule(v)
	return r, r == TwoFactorOff || r == TwoFactorAdmins || r == TwoFactorEveryone
}

// Covers reports whether the rule applies to a user.
func (r TwoFactorRule) Covers(admin bool) bool {
	return r == TwoFactorEveryone || (r == TwoFactorAdmins && admin)
}

// RequireTwoFactor returns the saved rule, off when unset. An unreadable rule is an error, never off.
func RequireTwoFactor(ctx context.Context, s *Store) (TwoFactorRule, error) {
	v, ok, err := s.Lookup(ctx, KeyRequireTwoFactor)
	if err != nil || !ok {
		return TwoFactorOff, err
	}
	r, ok := ParseTwoFactorRule(v)
	if !ok {
		return "", fmt.Errorf("settings: unknown %s value %q", KeyRequireTwoFactor, v)
	}
	return r, nil
}

var domainRe = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ParseDomains normalises domains, dropping duplicates. Its errors are safe to show.
func ParseDomains(in []string) ([]string, error) {
	out := []string{}
	for _, raw := range in {
		d := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "@")
		if len(d) > 253 || !domainRe.MatchString(d) {
			return nil, fmt.Errorf("%q isn't a valid domain. Use one like example.com.", raw) //nolint:staticcheck // shown to people
		}
		if !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	if len(out) > MaxSignupDomains {
		return nil, fmt.Errorf("Use at most %d domains.", MaxSignupDomains) //nolint:staticcheck // shown to people
	}
	return out, nil
}

// SignupDomains returns the domains new accounts may use; empty means any. An unreadable list is an error.
func SignupDomains(ctx context.Context, s *Store) ([]string, error) {
	v, ok, err := s.Lookup(ctx, KeySignupDomains)
	if err != nil || !ok {
		return []string{}, err
	}
	var out []string
	if err := json.Unmarshal([]byte(v), &out); err != nil || out == nil {
		return nil, errors.New("settings: " + KeySignupDomains + " is unreadable")
	}
	return out, nil
}

// SetSignupDomains saves domains from ParseDomains.
func SetSignupDomains(ctx context.Context, s *Store, domains []string) error {
	b, err := json.Marshal(domains)
	if err != nil {
		return err
	}
	return s.SetString(ctx, KeySignupDomains, string(b))
}
