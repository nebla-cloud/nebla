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

// Package apps is the list of apps a server can be created with.
package apps

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

const (
	// MaxScript is the largest install script in bytes.
	MaxScript = 32 << 10
	maxText   = 200
)

var (
	keyRE  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)
	userRE = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,64}$`)
)

// OS is a system an app installs on, as an image's os_flavor and os_version.
type OS struct {
	Flavor  string `json:"flavor"`
	Version string `json:"version"`
}

// App is one entry of the list.
type App struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Summary     string `json:"summary"`
	Website     string `json:"website"`
	OS          []OS   `json:"os"`
	MinMemoryMB int    `json:"min_memory_mb"`
	MinDiskGB   int    `json:"min_disk_gb"`
	// Port is where its web page answers on HTTPS; 0 when it has none.
	Port int `json:"port"`
	// Username is the admin the script creates with NEBLA_APP_PASSWORD; "" when the app has no login.
	Username string `json:"username"`
	// Retired apps can't be picked for a new server.
	Retired bool   `json:"retired"`
	Script  string `json:"script"`
}

// Supports reports whether the app installs on an image with this flavor and version.
func (a App) Supports(flavor, version string) bool {
	return slices.Contains(a.OS, OS{Flavor: flavor, Version: version})
}

// Validate checks everything Nebla relies on.
func (a App) Validate() error {
	u, err := url.Parse(a.Website)
	switch {
	case !keyRE.MatchString(a.Key):
		return errors.New("bad key")
	case strings.TrimSpace(a.Name) == "" || strings.TrimSpace(a.Summary) == "" || len(a.Name) > maxText || len(a.Summary) > maxText:
		return fmt.Errorf("name and summary must be 1-%d characters", maxText)
	case err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil:
		return errors.New("website must be an https URL")
	case len(a.OS) == 0 || slices.ContainsFunc(a.OS, func(o OS) bool { return o.Flavor == "" || o.Version == "" }):
		return errors.New("os needs at least one flavor and version")
	case a.MinMemoryMB <= 0 || a.MinDiskGB <= 0:
		return errors.New("min_memory_mb and min_disk_gb must be positive")
	case a.Port < 0 || a.Port > 65535:
		return errors.New("bad port")
	case a.Username != "" && !userRE.MatchString(a.Username):
		return errors.New("bad username")
	case !strings.HasPrefix(a.Script, "#!/bin/bash\n") || len(a.Script) > MaxScript:
		return fmt.Errorf("script must start with #!/bin/bash and be at most %d bytes", MaxScript)
	}
	return nil
}

//go:embed catalog
var files embed.FS

var builtin = mustLoad()

// mustLoad reads catalog/<key>.json, each with its script in catalog/<key>.sh.
func mustLoad() []App {
	names, err := files.ReadDir("catalog")
	if err != nil {
		panic(err)
	}
	var out []App
	for _, f := range names {
		key, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok {
			continue
		}
		meta, err := files.ReadFile("catalog/" + f.Name())
		if err != nil {
			panic(err)
		}
		script, err := files.ReadFile("catalog/" + key + ".sh")
		if err != nil {
			panic(err)
		}
		a := App{Key: key}
		if err = json.Unmarshal(meta, &a); err == nil {
			a.Script = string(script)
			err = a.Validate()
		}
		if err != nil || a.Key != key {
			panic(fmt.Sprintf("apps: %s: %v", key, err))
		}
		out = append(out, a)
	}
	return out
}

// Builtin is the list compiled into this build, by key.
func Builtin() []App { return slices.Clone(builtin) }

// Find returns the app with this key that a new server may use.
func Find(list []App, key string) (App, bool) {
	i := slices.IndexFunc(list, func(a App) bool { return a.Key == key && !a.Retired })
	if i < 0 {
		return App{}, false
	}
	return list[i], true
}
