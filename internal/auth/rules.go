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

package auth

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/settings"
)

var (
	// ErrEmailDomain refuses a new account outside the allowed email domains.
	ErrEmailDomain       = apierr.New(http.StatusUnprocessableEntity, "email_domain_not_allowed", "New accounts are limited to certain email domains.")
	errTwoFactorRequired = apierr.New(http.StatusForbidden, "two_factor_required", "Your administrator requires two-factor for this account, so it can’t be turned off.")
)

// twoFactorRequired reports whether the sign-in rule covers a user, reading through db.
func twoFactorRequired(ctx context.Context, db *ent.Client, admin bool) (bool, error) {
	rule, err := settings.RequireTwoFactor(ctx, settings.New(db))
	return rule.Covers(admin), err
}

// CheckEmailDomain returns ErrEmailDomain when no new account may use email's domain, reading through db.
func CheckEmailDomain(ctx context.Context, db *ent.Client, email string) error {
	domains, err := settings.SignupDomains(ctx, settings.New(db))
	if err != nil {
		return err
	}
	email = NormalizeEmail(email)
	if len(domains) > 0 && !slices.Contains(domains, email[strings.LastIndexByte(email, '@')+1:]) {
		return ErrEmailDomain
	}
	return nil
}
