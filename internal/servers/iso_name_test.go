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

package servers_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/stretchr/testify/require"
)

func TestNewISOKey(t *testing.T) {
	a, b := servers.NewISOKey(), servers.NewISOKey()
	require.Regexp(t, "^[a-z2-7]{12}$", a)
	require.NotEqual(t, a, b)
}

// Another panel on the same Proxmox numbers its servers from 1 too.
func TestSeedISOSparesOtherPanels(t *testing.T) {
	ctx := context.Background()
	e := workerEnv(t, &recorder{})
	e.App.PVE.AddTemplate("pve1", 9001, "ceph")
	e.Admin.CreateImage("debian", e.Location, 9001)
	first := e.CreateServer("first", nil)
	waitOK(t, e, first.ActionID)
	id := first.ServerID + 1
	var foreign []string
	for gen := 1; gen <= 3; gen++ {
		foreign = append(foreign, fmt.Sprintf("local:iso/nb-srv-%d-%d.iso", id, gen), fmt.Sprintf("local:iso/nb-srv-%d-%d-otherpanel.iso", id, gen))
	}
	for _, v := range foreign {
		e.App.PVE.PutVolume(v, []byte("theirs"))
	}
	spared := func(when string) {
		for _, v := range foreign {
			raw, ok := e.App.PVE.Volume(v)
			require.True(t, ok, "%s deleted %s", when, v)
			require.Equal(t, "theirs", string(raw), "%s overwrote %s", when, v)
		}
	}
	s := e.CreateServer("second", nil)
	require.Equal(t, id, s.ServerID)
	waitOK(t, e, s.ActionID)
	spared("create")
	row, err := e.App.Ent.Server.Get(ctx, id)
	require.NoError(t, err)
	require.Equal(t, genVolid(id, 1), *row.IsoVolid)

	waitOK(t, e, startAction(t, e, id, "rebuild", map[string]any{"image": "debian"}))
	spared("rebuild")

	del, _ := expect[actionBody](t, e.C.Send(http.MethodDelete, spath(id), nil), http.StatusOK)
	waitOK(t, e, del.Action.ID)
	spared("delete")
	for gen := 1; gen <= 3; gen++ {
		_, ok := e.App.PVE.Volume(genVolid(id, gen))
		require.False(t, ok, "generation %d left behind", gen)
	}
}

// Servers from before iso_key keep their file names, so upgrades still find and clean them up.
func TestSeedISONameWithoutKey(t *testing.T) {
	ctx := context.Background()
	e := workerEnv(t, &recorder{})
	s := e.CreateServer("web", nil)
	waitOK(t, e, s.ActionID)
	old := fmt.Sprintf("local:iso/nb-srv-%d-1.iso", s.ServerID)
	e.App.PVE.PutVolume(old, []byte("seed"))
	_, err := e.App.SQL.ExecContext(ctx, `update servers set iso_key = '', iso_volid = $2 where id = $1`, s.ServerID, old)
	require.NoError(t, err)
	del, _ := expect[actionBody](t, e.C.Send(http.MethodDelete, spath(s.ServerID), nil), http.StatusOK)
	waitOK(t, e, del.Action.ID)
	_, ok := e.App.PVE.Volume(old)
	require.False(t, ok)
}
