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

package webhooks

import (
	"crypto/rand"
	"encoding/base64"

	"github.com/nebla-cloud/nebla/internal/crypto"
)

const (
	secretPrefix = "whsec_"
	secretBytes  = 32
)

// newSecret returns a signing secret as people see it, and its key sealed for the database.
func newSecret(box *crypto.Box) (shown string, sealed []byte) {
	key := make([]byte, secretBytes)
	_, _ = rand.Read(key) // never fails
	return secretPrefix + base64.StdEncoding.EncodeToString(key), box.Seal(key)
}
