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

package settings_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/nebla-cloud/nebla/internal/settings"
	"github.com/nebla-cloud/nebla/internal/testutil"
	"github.com/stretchr/testify/require"
)

func TestParseDomains(t *testing.T) {
	got, err := settings.ParseDomains([]string{" Example.COM ", "@example.com", "mail.example.org", "xn--bcher-kva.example"})
	require.NoError(t, err)
	require.Equal(t, []string{"example.com", "mail.example.org", "xn--bcher-kva.example"}, got)
	got, err = settings.ParseDomains(nil)
	require.NoError(t, err)
	require.Equal(t, []string{}, got)
	for _, bad := range []string{"", "localhost", "*.example.com", "a@example.com", "example.com.", "-a.example", "exa mple.com", "bücher.example", strings.Repeat("a.", 130) + "com"} {
		_, err := settings.ParseDomains([]string{"ok.example", bad})
		require.Error(t, err, bad)
	}
	many := make([]string, settings.MaxSignupDomains+1)
	for i := range many {
		many[i] = fmt.Sprintf("d%d.example", i)
	}
	_, err = settings.ParseDomains(many)
	require.Error(t, err)
	_, err = settings.ParseDomains(many[1:])
	require.NoError(t, err)
}

func TestSignInRulesNeverFailOpen(t *testing.T) {
	ctx := context.Background()
	st := settings.New(testutil.NewEnt(t))
	rule, err := settings.RequireTwoFactor(ctx, st)
	require.NoError(t, err)
	require.Equal(t, settings.TwoFactorOff, rule)
	domains, err := settings.SignupDomains(ctx, st)
	require.NoError(t, err)
	require.Empty(t, domains)

	require.NoError(t, st.SetString(ctx, settings.KeyRequireTwoFactor, "sometimes"))
	_, err = settings.RequireTwoFactor(ctx, st)
	require.Error(t, err)
	for _, bad := range []string{"", "null", "{}", "example.com"} {
		require.NoError(t, st.SetString(ctx, settings.KeySignupDomains, bad))
		_, err = settings.SignupDomains(ctx, st)
		require.Error(t, err, bad)
	}
}

func TestOSCatalogOnline(t *testing.T) {
	ctx := context.Background()
	st := settings.New(testutil.NewEnt(t))
	on := func() bool {
		v, err := settings.OSCatalogOnline(ctx, st)
		require.NoError(t, err)
		return v
	}
	require.True(t, on(), "unset")
	require.NoError(t, st.SetString(ctx, settings.KeyOSCatalogOnline, "false"))
	require.False(t, on())
	require.NoError(t, st.SetString(ctx, settings.KeyOSCatalogOnline, "sometimes"))
	require.True(t, on(), "unreadable")

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err := settings.OSCatalogOnline(cancelled, st)
	require.Error(t, err)
}
