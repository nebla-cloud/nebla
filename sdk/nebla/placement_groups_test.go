// Copyright (C) 2026 The Nebla contributors
// SPDX-License-Identifier: Apache-2.0

package nebla

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPlacementGroupsListGet(t *testing.T) {
	c, f := newFake(t)
	ctx := context.Background()
	f.handle("GET", "/v1/placement_groups", 200, "getPlacementGroups")
	f.handle("GET", "/v1/placement_groups/6", 200, "getPlacementGroup")
	gs, meta, err := c.PlacementGroups.List(ctx, PlacementGroupListOpts{ListOpts: ListOpts{Page: 2}, Name: "db", LabelSelector: "env=prod"})
	require.NoError(t, err)
	r, _ := f.last()
	q := r.URL.Query()
	assert.Equal(t, "2", q.Get("page"))
	assert.Equal(t, "db", q.Get("name"))
	assert.Equal(t, "env=prod", q.Get("label_selector"))
	assert.Equal(t, 1, meta.TotalEntries)
	require.Len(t, gs, 1)

	all, err := c.PlacementGroups.All(ctx, PlacementGroupListOpts{})
	require.NoError(t, err)
	assert.Len(t, all, 1)

	g, err := c.PlacementGroups.Get(ctx, 6)
	require.NoError(t, err)
	members := []PlacementGroupServer{{Server: 7, Name: "db-1"}, {Server: 8, Name: "db-2"}}
	assert.Equal(t, &PlacementGroup{
		ID: 6, Name: "db", Labels: map[string]string{"env": "prod"}, Servers: members, Separated: false,
		Conflicts: [][]PlacementGroupServer{members}, Created: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}, g)

	g, err = c.PlacementGroups.GetByName(ctx, "db")
	require.NoError(t, err)
	assert.Equal(t, int64(6), g.ID)
	_, err = c.PlacementGroups.GetByName(ctx, "d")
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestPlacementGroupWrites(t *testing.T) {
	c, f := newFake(t)
	ctx := context.Background()
	f.handle("POST", "/v1/placement_groups", 201, "postPlacementGroups")
	f.handle("PUT", "/v1/placement_groups/6", 200, "putPlacementGroup")
	f.handle("DELETE", "/v1/placement_groups/6", 204, "")
	g, err := c.PlacementGroups.Create(ctx, PlacementGroupCreateOpts{Name: "db", Labels: map[string]string{"a": "b"}})
	require.NoError(t, err)
	assert.Equal(t, int64(6), g.ID)
	assert.JSONEq(t, `{"name":"db","labels":{"a":"b"}}`, bodyString(f))
	_, err = c.PlacementGroups.Create(ctx, PlacementGroupCreateOpts{Name: "db"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"db"}`, bodyString(f))

	_, err = c.PlacementGroups.Update(ctx, 6, PlacementGroupUpdateOpts{Name: Ptr("new")})
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"new"}`, bodyString(f))
	_, err = c.PlacementGroups.Update(ctx, 6, PlacementGroupUpdateOpts{Labels: Ptr(map[string]string{})})
	require.NoError(t, err)
	assert.JSONEq(t, `{"labels":{}}`, bodyString(f))

	require.NoError(t, c.PlacementGroups.Delete(ctx, 6))
	r, _ := f.last()
	assert.Equal(t, "DELETE", r.Method)
}

func TestServerPlacementGroup(t *testing.T) {
	c, f := newFake(t)
	ctx := context.Background()
	f.handle("POST", "/v1/servers", 201, "postServers")
	f.handle("PUT", "/v1/servers/7", 200, "putServer")
	res, err := c.Servers.Create(ctx, ServerCreateOpts{Name: "a", ServerType: "small", Image: "i", Location: "l", PlacementGroup: "db"})
	require.NoError(t, err)
	assert.Equal(t, "db", jsonBody(t, f)["placement_group"])
	assert.Equal(t, &PlacementGroupRef{ID: 6, Name: "db"}, res.Server.PlacementGroup)

	for _, ref := range []string{"db", ""} {
		_, err = c.Servers.Update(ctx, 7, ServerUpdateOpts{PlacementGroup: &ref})
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"placement_group": ref}, jsonBody(t, f))
	}
}
