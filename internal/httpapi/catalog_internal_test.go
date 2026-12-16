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
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestImportStatus(t *testing.T) {
	ok, why := importStatus(true, "", nil)
	require.True(t, ok)
	require.Empty(t, why)
	ok, why = importStatus(false, "Image imports are off.", nil)
	require.False(t, ok)
	require.Equal(t, "Image imports are off.", why)
	ok, why = importStatus(false, "", errors.New("db down"))
	require.False(t, ok)
	require.Equal(t, "Can't check this location right now.", why)
}
