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

package osimages_test

import (
	"crypto/ed25519"
	"testing"

	"github.com/nebla-cloud/nebla/internal/osimages"
	"github.com/stretchr/testify/require"
)

func TestVerify(t *testing.T) {
	pub1, priv1, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	pub2, priv2, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	_, foreign, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	keys := []ed25519.PublicKey{pub1, pub2}
	list := []byte(`{"schema":1}`)

	sig := osimages.Sign(priv1, list)
	require.NoError(t, osimages.Verify(keys, list, sig))
	require.NoError(t, osimages.Verify(keys, list, sig+"\n"))
	require.NoError(t, osimages.Verify(keys, list, osimages.Sign(priv2, list)))

	bad := func(err error) { t.Helper(); require.ErrorIs(t, err, osimages.ErrSignature) }
	bad(osimages.Verify(keys, []byte(`{"schema":2}`), sig))
	bad(osimages.Verify(keys, list, osimages.Sign(foreign, list)))
	bad(osimages.Verify(keys, list, "not base64!"))
	bad(osimages.Verify(keys, list, ""))
	bad(osimages.Verify(nil, list, sig))
	bad(osimages.Verify([]ed25519.PublicKey{{}}, list, sig))
}
