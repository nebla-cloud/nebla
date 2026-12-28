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
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/catalogbuild"
	"github.com/nebla-cloud/nebla/internal/osimages"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
)

var sparePub, sparePriv = func() (ed25519.PublicKey, ed25519.PrivateKey) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	return pub, priv
}()

// spareEnv is newEnv trusting the active key and then the spare one.
func spareEnv(t *testing.T) *env {
	e := newEnv(t)
	osimages.SetKeys(e.svc, testPub, sparePub)
	return e
}

func (e *env) spareSave(body []byte) (bool, error) {
	return osimages.SaveList(e.svc, context.Background(), body, osimages.Sign(sparePriv, body))
}

func (e *env) requireSpareSaves(body []byte) {
	e.t.Helper()
	saved, err := e.spareSave(body)
	require.NoError(e.t, err)
	require.True(e.t, saved)
}

func TestSpareKeyReplacesList(t *testing.T) {
	t.Run("extra key", func(t *testing.T) {
		e := spareEnv(t)
		require.True(t, e.save(successor(t, 100, listEntry("evil-1"))))
		e.requireSpareSaves(successor(t, 50))
		require.Equal(t, []string{"debian-13", "alma-10"}, keysOf(t, e.svc))
	})
	t.Run("serial ahead", func(t *testing.T) {
		e := spareEnv(t)
		require.True(t, e.save(successor(t, time.Now().Add(23*time.Hour).Unix())))
		e.requireSpareSaves(successor(t, time.Now().Unix(), listEntry("new-1")))
		require.Contains(t, keysOf(t, e.svc), "new-1")
	})
	t.Run("same serial", func(t *testing.T) {
		e := spareEnv(t)
		require.True(t, e.save(successor(t, 10, listEntry("evil-1"))))
		e.requireSpareSaves(successor(t, 10))
	})
	t.Run("active key refused afterwards", func(t *testing.T) {
		e := spareEnv(t)
		e.requireSpareSaves(successor(t, 10))
		before := e.stored()
		for _, serial := range []int64{5, 100} {
			body := successor(t, serial, listEntry("evil-1"))
			saved, err := osimages.SaveList(e.svc, context.Background(), body, osimages.Sign(testPriv, body))
			require.ErrorContains(t, err, "replaced key")
			require.False(t, saved)
			require.Equal(t, before, e.stored())
		}
	})
	t.Run("equal rank", func(t *testing.T) {
		e := spareEnv(t)
		e.requireSpareSaves(successor(t, 20, listEntry("new-1")))
		saved, err := e.spareSave(successor(t, 15, listEntry("new-1")))
		require.NoError(t, err)
		require.False(t, saved)
		saved, err = e.spareSave(successor(t, 30))
		require.ErrorContains(t, err, "was deleted")
		require.False(t, saved)
		e.requireSpareSaves(successor(t, 30, listEntry("new-1")))
	})
	t.Run("built-in limits still apply", func(t *testing.T) {
		e := spareEnv(t)
		osimages.SetBuiltinSerial(e.svc, 50)
		require.True(t, e.save(successor(t, 60)))
		before := e.stored()
		for _, serial := range []int64{49, 50} {
			saved, err := e.spareSave(successor(t, serial))
			require.NoError(t, err)
			require.False(t, saved)
		}
		_, err := e.spareSave(successor(t, time.Now().Add(25*time.Hour).Unix()))
		require.ErrorContains(t, err, "ahead of the clock")
		_, err = e.spareSave(rawList(t, 70, listEntry("debian-13")))
		require.ErrorContains(t, err, "was deleted")
		require.Equal(t, before, e.stored())
	})
}

func TestTemplateOfDroppedKey(t *testing.T) {
	ctx := context.Background()
	// thief saves an active-signed list with one more raw entry.
	thief := func(t *testing.T, e *env) {
		require.True(t, e.save(successor(t, 100, listEntry("evil-1", "format", "raw"))))
	}
	volume := func(row int64, format string) string {
		return fmt.Sprintf("imp:import/nebla-evil-1-%s-%d.%s", debianSum[:12], row, format)
	}
	halfBuilt := func(e *env, row *ent.CatalogBuild) string {
		require.NoError(t, row.Update().SetStep(osimages.StepCreate).SetNewVmid(7000).SetNewNonce("aa").SetBuildNode("pve1").
			SetNewFile("x.img").SetNewChecksum(debianSum).Exec(ctx))
		e.pve.AddVM("pve1", 7000, "nebla-evil-1")
		e.pve.SetVMConfig(7000, "tags", "nebla-tpl;"+osimages.TemplateTag(row.ID, "aa"))
		vol := volume(row.ID, "raw")
		e.pve.PutVolume(vol, []byte("img"))
		return vol
	}

	t.Run("remove", func(t *testing.T) {
		e := spareEnv(t)
		loc := e.location("eu-1", "local-lvm", "imp")
		thief(t, e)
		_, err := e.svc.Enable(ctx, "evil-1", loc)
		require.NoError(t, err)
		rows := e.rows("evil-1", loc)
		require.Len(t, rows, 2)
		e.markReady(rows[0].ID, 8001, "n1")
		e.addTpl(8001, "nebla-tpl;"+osimages.TemplateTag(rows[0].ID, "n1"))
		vol := halfBuilt(e, rows[1])
		require.NoError(t, e.ent.CatalogBuild.UpdateOneID(rows[1].ID).SetStatus(catalogbuild.StatusFailed).Exec(ctx))
		require.NoError(t, db.WithTx(ctx, e.sql, func(_ *sql.Tx, etx *ent.Client) error {
			_, err := e.cat.CreateCatalogImage(ctx, etx, "evil-1", "evil-1", "Evil", "debian", "13")
			return err
		}))
		e.requireSpareSaves(successor(t, 50))

		es := listed(t, e, "evil-1")
		require.NotNil(t, es)
		require.True(t, es.Retired)
		require.Equal(t, "Evil", es.Description)
		require.Equal(t, "retired", es.Locations[0].State)
		_, err = e.svc.Enable(ctx, "evil-1", loc)
		requireCode(t, err, 409, "catalog_retired")
		_, err = e.svc.Refresh(ctx, "evil-1", loc)
		requireCode(t, err, 409, "catalog_retired")

		_, err = e.svc.Disable(ctx, "evil-1", loc)
		require.NoError(t, err)
		require.Len(t, e.jobArgs(osimages.KindRetire), 1)
		require.NoError(t, e.retireWork(loc, 8001, osimages.TemplateTag(rows[0].ID, "n1")))
		for _, a := range e.cleanupJobs() {
			require.NoError(t, e.cleanupWork(a))
		}
		require.False(t, e.vmExists(8001))
		require.False(t, e.vmExists(7000))
		require.False(t, e.volExists(vol))
		require.Nil(t, listed(t, e, "evil-1"))
		require.NotContains(t, keysOf(t, e.svc), "evil-1")
	})

	t.Run("running build", func(t *testing.T) {
		e := spareEnv(t)
		loc := e.location("eu-1", "ceph", "imp")
		thief(t, e)
		_, err := e.svc.Enable(ctx, "evil-1", loc)
		require.NoError(t, err)
		row := e.rows("evil-1", loc)[0]
		vol := halfBuilt(e, row)
		e.requireSpareSaves(successor(t, 50))

		job := &river.Job[osimages.BuildArgs]{JobRow: &rivertype.JobRow{ID: *row.RiverJobID, Attempt: 1, MaxAttempts: 7},
			Args: osimages.BuildArgs{BuildID: row.ID}}
		require.Error(t, osimages.NewBuildWorker(e.svc).Work(ctx, job))
		got, err := e.ent.CatalogBuild.Get(ctx, row.ID)
		require.NoError(t, err)
		require.Equal(t, catalogbuild.StatusFailed, got.Status)
		require.Contains(t, *got.ErrorMessage, "this catalog entry was removed")
		require.False(t, e.vmExists(7000))
		require.False(t, e.volExists(vol))
	})
}
