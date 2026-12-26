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
package audit

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"

	"github.com/nebla-cloud/nebla/internal/ent"
)

// nameColumns is where each resource type keeps its name. Types without one, such as backups, stay unnamed.
var nameColumns = map[string][2]string{
	"alert":               {"alerts", "name"},
	"api_token":           {"api_tokens", "name"},
	"firewall":            {"firewalls", "name"},
	"floating_ip":         {"ip_addresses", "name"},
	"image":               {"images", "name"},
	"invite":              {"invites", "email"},
	"location":            {"locations", "name"},
	"location_enrollment": {"location_enrollments", "name"},
	"network":             {"networks", "name"},
	"node":                {"nodes", "name"},
	"passkey":             {"webauthn_credentials", "name"},
	"placement_group":     {"placement_groups", "name"},
	"primary_ip":          {"ip_addresses", "name"},
	"project":             {"projects", "name"},
	"server":              {"servers", "name"},
	"server_type":         {"server_types", "name"},
	"snapshot":            {"snapshots", "name"},
	"ssh_key":             {"ssh_keys", "name"},
	"user":                {"users", "email"},
	"volume":              {"volumes", "name"},
	"webhook":             {"webhooks", "name"},
}

// NamedTypes lists the resource types whose names Record can look up.
func NamedTypes() []string { return slices.Sorted(maps.Keys(nameColumns)) }

// lookupName returns "" for an unknown type or a missing row.
func lookupName(ctx context.Context, tx *ent.Client, typ string, id int64) (string, error) {
	col, ok := nameColumns[typ]
	if !ok {
		return "", nil
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+col[1]+" FROM "+col[0]+" WHERE id = $1", id)
	if err != nil {
		return "", err
	}
	var name sql.NullString
	if rows.Next() {
		err = rows.Scan(&name)
	}
	return name.String, errors.Join(err, rows.Err(), rows.Close())
}
