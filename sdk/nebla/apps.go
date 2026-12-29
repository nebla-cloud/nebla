// Copyright (C) 2026 The Nebla contributors
// SPDX-License-Identifier: Apache-2.0

package nebla

import (
	"context"

	"github.com/nebla-cloud/nebla/sdk/nebla/internal/wire"
)

// AppOS is a system an app installs on, matching an image's OSFlavor and OSVersion.
type AppOS struct {
	Flavor  string `json:"flavor"`
	Version string `json:"version"`
}

// App is an app a server can be created with.
type App struct {
	Key         string  `json:"key"`
	MinDiskGB   int     `json:"min_disk_gb"`
	MinMemoryMB int     `json:"min_memory_mb"`
	Name        string  `json:"name"`
	OS          []AppOS `json:"os"`
	// Port is the HTTPS port of its web page; nil when it has none.
	Port    *int   `json:"port"`
	Summary string `json:"summary"`
	// Username is its admin user; nil when it has no login.
	Username *string `json:"username"`
	Website  string  `json:"website"`
}

func appFromWire(w wire.App) App {
	a := App{Key: w.Key, Name: w.Name, Summary: w.Summary, Website: w.Website, OS: make([]AppOS, len(w.Os)),
		MinMemoryMB: w.MinMemoryMb, MinDiskGB: w.MinDiskGb, Port: w.Port, Username: w.Username}
	for i, o := range w.Os {
		a.OS[i] = AppOS{Flavor: o.Flavor, Version: o.Version}
	}
	return a
}

// AppsService works with apps.
type AppsService struct{ c *Client }

// All returns every app a server can be created with.
func (s *AppsService) All(ctx context.Context) ([]App, error) {
	var w struct {
		Apps []wire.App `json:"apps"`
	}
	if err := s.c.do(ctx, "GET", "/apps", nil, nil, &w); err != nil {
		return nil, err
	}
	return mapSlice(w.Apps, appFromWire), nil
}
