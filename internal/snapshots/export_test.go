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

package snapshots

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/nebla-cloud/nebla/internal/fetch"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/servers"
)

// SetAfterStep makes the create workers built from o call f once each step is saved.
func SetAfterStep(o WorkerOptions, f func(step int)) WorkerOptions {
	o.afterStep = f
	return o
}

// SetAfterCreatePost makes the create workers built from o call f once the create POST returns.
func SetAfterCreatePost(o WorkerOptions, f func()) WorkerOptions {
	o.afterCreatePost = f
	return o
}

// SetFetchClient makes the import workers built from o download through f(mode).
func SetFetchClient(o WorkerOptions, f func(fetch.Mode) *http.Client) WorkerOptions {
	o.fetchClient = f
	return o
}

// SetPVEFor makes workers built from o reach Proxmox through f instead of the catalog.
func SetPVEFor(o WorkerOptions, f func(ctx context.Context, locationID int64) (pve.Client, error)) WorkerOptions {
	o.pveFor = f
	return o
}

var (
	ParseChecksum = parseChecksum
)

// ImportName is the default name for an import from rawURL.
func ImportName(rawURL string, now time.Time) string { return importName(urlFileName(rawURL), now) }

// InferFormat is the format an import from rawURL has, given the member's choice.
func InferFormat(rawURL, given string) (string, error) {
	return inferFormat(urlFileName(rawURL), given, "URL")
}

// HeaderCheck wraps r in the image header check for format.
func HeaderCheck(r io.Reader, format string) io.Reader { return newHeaderCheck(r, format) }

// FinishHeaderCheck settles a header check that never saw the end of its input.
func FinishHeaderCheck(r io.Reader) error { return r.(*headerCheck).finish() }

// UploadOutcome is what the import job reads of an upload session.
func UploadOutcome(u *Uploads, id int64) (done bool, fail *servers.Failure, alive bool) {
	return u.outcome(id)
}
