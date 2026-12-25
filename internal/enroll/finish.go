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

package enroll

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/locationenrollment"
	"github.com/nebla-cloud/nebla/internal/pve"
)

type FinishInput struct {
	URL, DiskStorage, ISOStorage, ImportStorage string
	// VolumeStorage nil keeps a re-enrolled location's value.
	VolumeStorage *string
}

// Finished is the connected location plus optional pveum commands for the admin to run.
type Finished struct {
	Location catalog.Location
	Cleanup  []string
}

// pveTokenNameRe is PVE's token name pattern; other old names get no cleanup command.
var pveTokenNameRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]*$`)

// validStorages checks vol, the explicit volume storage, if set; "" leaves the disk storages to volume_storage_ok.
func validStorages(rep Report, in FinishInput, vol string) error {
	find := func(id string) (ReportStorage, bool) {
		i := slices.IndexFunc(rep.Storages, func(s ReportStorage) bool { return s.ID == id })
		if i < 0 {
			return ReportStorage{}, false
		}
		return rep.Storages[i], true
	}
	if st, ok := find(in.DiskStorage); !ok || !slices.Contains(st.Content, "images") {
		return invalidInput(fmt.Sprintf("disk_storage %q is not a reported storage with images content", in.DiskStorage))
	}
	if st, ok := find(in.ISOStorage); !ok || !st.NeblaISO || !slices.Contains(st.Content, "iso") {
		return invalidInput(fmt.Sprintf("iso_storage %q is not a reported Nebla ISO storage with iso content", in.ISOStorage))
	}
	if in.ImportStorage != "" {
		if st, ok := find(in.ImportStorage); !ok || !st.NeblaISO || !slices.Contains(st.Content, "import") {
			return invalidInput(fmt.Sprintf("import_storage %q is not a reported Nebla ISO storage with import content", in.ImportStorage))
		}
	}
	if vol != "" {
		if st, ok := find(vol); !ok || !st.NeblaISO || !slices.Contains(st.Content, "images") {
			return invalidInput(fmt.Sprintf("volume_storage %q is not a reported Nebla ISO storage with images content; re-run the setup command", vol))
		}
	}
	return nil
}

// volumeStorages resolves where volumes go: vol, else the disk storage of every node, overrides included.
func volumeStorages(vol, disk string, cur *catalog.Location) []string {
	if vol != "" {
		return []string{vol}
	}
	out := []string{disk}
	if cur != nil {
		for _, n := range cur.Nodes {
			if n.DiskStorageOverride != "" && !slices.Contains(out, n.DiskStorageOverride) {
				out = append(out, n.DiskStorageOverride)
			}
		}
	}
	return out
}

func finishURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.User != nil {
		return nil, invalidInput("url must be a base URL like https://host:8006")
	}
	return u, nil
}

// Finish pins the node certificate and creates or updates the location; the row survives any failure.
func (s *Service) Finish(ctx context.Context, id int64, in FinishInput) (Finished, error) {
	if s.boxErr != nil {
		return Finished{}, s.boxErr
	}
	in.DiskStorage, in.ISOStorage = strings.TrimSpace(in.DiskStorage), strings.TrimSpace(in.ISOStorage)
	in.ImportStorage = strings.TrimSpace(in.ImportStorage)
	vol := ""
	if in.VolumeStorage != nil {
		vol = strings.TrimSpace(*in.VolumeStorage)
		in.VolumeStorage = &vol
	}
	r, err := s.db.LocationEnrollment.Get(ctx, id)
	if err != nil {
		return Finished{}, notFound(err)
	}
	if r.State != locationenrollment.StateReported {
		return Finished{}, stateErr("the node has not reported yet")
	}
	if !s.now().Before(r.ExpiresAt) {
		return Finished{}, errExpired
	}
	var rep Report
	if err := json.Unmarshal(r.Report, &rep); err != nil {
		return Finished{}, fmt.Errorf("enroll: stored report: %w", err)
	}
	u, err := finishURL(in.URL)
	if err != nil {
		return Finished{}, err
	}
	var cur *catalog.Location
	if r.LocationID != nil {
		l, err := s.o.Catalog.GetLocation(ctx, *r.LocationID)
		if err != nil {
			return Finished{}, err
		}
		cur = &l
		if in.VolumeStorage == nil {
			vol = l.VolumeStorage
		}
	}
	vols := volumeStorages(vol, in.DiskStorage, cur)
	if err := validStorages(rep, in, vol); err != nil {
		return Finished{}, err
	}
	fingerprints := make([]string, 0, len(rep.Nodes))
	for _, node := range rep.Nodes {
		fingerprints = append(fingerprints, node.Fingerprint)
	}
	seen, err := s.o.VerifyLeafFingerprint(ctx, u.String(), fingerprints)
	if errors.Is(err, pve.ErrFingerprint) {
		return Finished{}, apierr.New(http.StatusUnprocessableEntity, "fingerprint_mismatch",
			fmt.Sprintf("the certificate at %s (%s) is not one the node reported", u.Host, seen))
	}
	if err != nil {
		return Finished{}, apierr.New(http.StatusUnprocessableEntity, "pve_unreachable",
			"cannot read the certificate at "+u.Host+": "+err.Error())
	}
	secret, err := s.box.Open(r.TokenSecret)
	if err != nil {
		return Finished{}, err
	}
	sec := string(secret)
	li := catalog.LocationInput{Name: r.Name, Description: r.Description, DiskStorage: in.DiskStorage,
		ISOStorage: in.ISOStorage, ImportStorage: in.ImportStorage, VolumeStorage: in.VolumeStorage,
		PVE: catalog.PVEInput{URL: u.String(), TokenID: r.TokenID, TokenSecret: &sec, CAFingerprint: seen}}
	if rep.BackupStorage != "" {
		li.BackupStorage = &rep.BackupStorage
	}
	var cleanup []string
	for _, st := range rep.Storages {
		if st.NeblaISO && st.ID != in.ISOStorage && st.ID != in.ImportStorage && !slices.Contains(vols, st.ID) {
			cleanup = append(cleanup, "pveum acl delete /storage/"+st.ID+" --users nebla@pve --roles NeblaISO")
		}
	}
	var loc catalog.Location
	if cur == nil {
		loc, err = s.o.Catalog.CreateLocation(ctx, li)
	} else {
		li.Name, li.Description = cur.Name, cur.Description
		if loc, err = s.o.Catalog.UpdateLocation(ctx, cur.ID, li); err == nil {
			if old, ok := strings.CutPrefix(cur.TokenID, "nebla@pve!"); ok && cur.TokenID != r.TokenID && pveTokenNameRe.MatchString(old) {
				cleanup = append(cleanup, "pveum user token remove nebla@pve "+old)
			}
		}
	}
	if err != nil {
		return Finished{}, err
	}
	// The location is done; a leftover row is reclaimed by the sweep.
	err = s.withTx(ctx, func(tx *ent.Client) error {
		if err := tx.LocationEnrollment.DeleteOneID(id).Exec(ctx); err != nil && !ent.IsNotFound(err) {
			return err
		}
		return record(ctx, tx, audit.LocationEnrollmentFinish, r, audit.Resource{Type: "location", ID: loc.ID, Name: loc.Name})
	})
	if err != nil {
		s.o.Logger.ErrorContext(ctx, "enroll: delete finished enrollment", "enrollment_id", id, "err", err)
	}
	return Finished{Location: loc, Cleanup: cleanup}, nil
}
