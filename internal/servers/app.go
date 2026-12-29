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

package servers

import (
	"context"
	"slices"

	"github.com/nebla-cloud/nebla/internal/apps"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/cloudinit"
	"github.com/nebla-cloud/nebla/internal/crypto"
	"github.com/nebla-cloud/nebla/internal/ent"
)

// AppPassword is a new app admin password; it prints redacted.
type AppPassword struct{ Value string }

const redactedAppPassword = "AppPassword(redacted)"

func (AppPassword) String() string   { return redactedAppPassword }
func (AppPassword) GoString() string { return redactedAppPassword }

// AppRef is the app a server was created with.
type AppRef struct {
	Key, Name, Website string
	// Port is 0 when the app has no web page, and Username "" when it has no login.
	Port     int
	Username string
}

func appRef(row *ent.Server) *AppRef {
	a := row.App
	if a == nil {
		return nil
	}
	return &AppRef{Key: a.Key, Name: a.Name, Website: a.Website, Port: a.Port, Username: a.Username}
}

// Apps is the list new servers can pick from.
func (s *Service) Apps(ctx context.Context) ([]apps.App, error) {
	list, err := s.o.Apps(ctx)
	return slices.DeleteFunc(slices.Clone(list), func(a apps.App) bool { return a.Retired }), err
}

// currentApp is the listed version of a server's app, so a rebuild gets fixes; its own copy if the app isn't offered any more.
func (s *Service) currentApp(ctx context.Context, own *apps.App) (*apps.App, error) {
	list, err := s.o.Apps(ctx)
	if err != nil {
		return nil, err
	}
	if a, ok := apps.Find(list, own.Key); ok {
		return &a, nil
	}
	return own, nil
}

// pickApp finds the app key for a new server with this image and type.
func (s *Service) pickApp(ctx context.Context, key string, img catalog.Image, typ catalog.ServerType) (*apps.App, error) {
	list, err := s.o.Apps(ctx)
	if err != nil {
		return nil, err
	}
	a, ok := apps.Find(list, key)
	switch {
	case !ok:
		return nil, invalid("app %q does not exist", key)
	case !a.Supports(img.OSFlavor, img.OSVersion):
		return nil, invalid("%s can't be installed on image %s", a.Name, img.Name)
	case typ.MemoryMB < a.MinMemoryMB:
		return nil, invalid("%s needs a server type with at least %d MB of memory", a.Name, a.MinMemoryMB)
	case typ.DiskGB < a.MinDiskGB:
		return nil, invalid("%s needs a server type with at least %d GB of disk", a.Name, a.MinDiskGB)
	}
	return &a, nil
}

// makeAppPassword makes a's admin password and its sealed copy; both are empty when a has no login.
func (s *Service) makeAppPassword(a *apps.App) (AppPassword, []byte, error) {
	if a == nil || a.Username == "" {
		return AppPassword{}, nil, nil
	}
	if s.o.Box == nil {
		return AppPassword{}, nil, invalid("apps with a login need PANEL_SECRET_KEY to be set")
	}
	pw, err := generatePassword()
	if err != nil {
		return AppPassword{}, nil, err
	}
	return AppPassword{Value: pw}, s.o.Box.Seal([]byte(pw)), nil
}

// appInstalls reports whether a can be installed with secret, which is gone once a server has started.
func appInstalls(a *apps.App, secret []byte) bool {
	return a != nil && (a.Username == "" || len(secret) > 0)
}

// setApp puts a on the setup disk. Leave it out for a disk that has booted: the server has its own copy by then.
func setApp(in *cloudinit.Input, box *crypto.Box, a *apps.App, secret []byte) error {
	if !appInstalls(a, secret) {
		return nil
	}
	if a.Username != "" {
		if box == nil {
			return permanent("no key to open the app password with")
		}
		pw, err := box.Open(secret)
		if err != nil {
			return permanent("open the app password: %s", err)
		}
		in.AppPassword = string(pw)
	}
	in.AppScript = a.Script
	return nil
}

// MarkBooted records that the installed system started, and erases the app password it used.
func MarkBooted(u *ent.ServerUpdateOne) *ent.ServerUpdateOne {
	return u.SetPasswordBooted(true).ClearAppSecret()
}
