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

	"github.com/nebla-cloud/nebla/internal/ent/setting"
)

// KeySSO holds the SSO row as JSON.
const KeySSO = "sso"

// SSO is the saved single sign-on configuration. Secret is sealed and base64 encoded.
type SSO struct {
	Name           string `json:"name"`
	Issuer         string `json:"issuer"`
	ClientID       string `json:"client_id"`
	Secret         string `json:"secret"`
	CreateAccounts bool   `json:"create_accounts"`
	TrustEmail     bool   `json:"trust_email"`
	// Only stops members from signing in any other way.
	Only bool `json:"only"`
	// Proved is set once someone has signed in with this address and client ID.
	Proved bool `json:"proved"`
}

// GetSSO returns the saved configuration, or nil when there is none. An unreadable row is an error.
func GetSSO(ctx context.Context, s *Store) (*SSO, error) {
	v, ok, err := s.Lookup(ctx, KeySSO)
	if err != nil || !ok {
		return nil, err
	}
	var out SSO
	if err := json.Unmarshal([]byte(v), &out); err != nil || out.Issuer == "" {
		return nil, errors.New("settings: " + KeySSO + " is unreadable")
	}
	return &out, nil
}

// SSOOnly reports whether members must use SSO.
func SSOOnly(ctx context.Context, s *Store) (bool, error) {
	c, err := GetSSO(ctx, s)
	return c != nil && c.Only, err
}

// SetSSO saves c.
func SetSSO(ctx context.Context, s *Store, c SSO) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return s.SetString(ctx, KeySSO, string(b))
}

// ProveSSO marks c as proved unless the configuration changed since it was read.
func ProveSSO(ctx context.Context, s *Store, c SSO) error {
	if c.Proved {
		return nil
	}
	old, err := json.Marshal(c)
	if err != nil {
		return err
	}
	c.Proved = true
	next, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return s.db.Setting.Update().Where(setting.ID(KeySSO), setting.Value(string(old))).SetValue(string(next)).Exec(ctx)
}
