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
	"crypto/ed25519"
	"encoding/base64"
	"errors"
)

var ErrSignature = errors.New("osimages: bad list signature")

// ListKeys are the public keys a downloaded OS or app list may be signed with. A list signed
// with a later key replaces one signed with an earlier key, never the reverse.
// To retire a key, drop it from the front and add its successor at the end; panels that saved a list from the spare key
// refuse one from any key placed before it.
var ListKeys = []ed25519.PublicKey{
	mustKey("/T+P2oxCqQWqhInOii7fmxbzAamq3fs+hOw7dphJwrs="), // active
	mustKey("MNX2uFfRn/4++7PbXA7Wo/TIG1pX34rhQVAToT2eiYI="), // spare, kept offline
}

func mustKey(s string) ed25519.PublicKey {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != ed25519.PublicKeySize {
		panic("osimages: bad list key " + s)
	}
	return b
}

// Sign returns the base64 signature of list.
func Sign(priv ed25519.PrivateKey, list []byte) string {
	return base64.StdEncoding.EncodeToString(ed25519.Sign(priv, list))
}

// Verify checks that sig is a signature of list by one of keys.
func Verify(keys []ed25519.PublicKey, list []byte, sig string) error {
	_, err := signer(keys, list, sig)
	return err
}

// signer returns the index in keys of the key that signed list.
func signer(keys []ed25519.PublicKey, list []byte, sig string) (int, error) {
	raw, err := base64.StdEncoding.DecodeString(sig)
	if err != nil {
		return 0, ErrSignature
	}
	for i, k := range keys {
		if len(k) == ed25519.PublicKeySize && ed25519.Verify(k, list, raw) {
			return i, nil
		}
	}
	return 0, ErrSignature
}
