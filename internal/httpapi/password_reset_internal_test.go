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

package httpapi

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestResetLimiterRefillsOverFifteenMinutes(t *testing.T) {
	now := time.Now()
	l := newResetLimiter()
	l.SetClock(func() time.Time { return now })
	for range 10 {
		require.True(t, l.Allow("203.0.113.9"))
	}
	require.False(t, l.Allow("203.0.113.9"))
	now = now.Add(89 * time.Second)
	require.False(t, l.Allow("203.0.113.9"))
	now = now.Add(2 * time.Second)
	require.True(t, l.Allow("203.0.113.9"))
	require.False(t, l.Allow("203.0.113.9"))
	now = now.Add(15 * time.Minute)
	for range 10 {
		require.True(t, l.Allow("203.0.113.9"))
	}
	require.False(t, l.Allow("203.0.113.9"))
}
