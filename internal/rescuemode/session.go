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

// Package rescuemode contains the durable boot journal and its PVE invariants.
package rescuemode

import "time"

const (
	Inactive = "inactive"
	Entering = "entering"
	Active   = "active"
	Exiting  = "exiting"
	Recovery = "recovery_required"
	Enter    = "enter_rescue"
	Exit     = "exit_rescue"
)

type Session struct {
	ID                      string
	ActionID                int64
	Attempt                 int
	Node, Storage           string
	VMID                    int
	Force, Start            bool
	StartAction             int64
	EnteredAt               *time.Time
	ErrorCode               string
	Original, Before, Patch map[string]string
	Live, Seed              string
	LiveSize, SeedSize      int64
	SeedInput               *Seed
	Step, Intent, UPID      string
}

type Seed struct {
	Version    int         `json:"version"`
	Hash       string      `json:"password_hash"`
	Keys       []string    `json:"keys"`
	Interfaces []Interface `json:"interfaces"`
	DNS        []string    `json:"dns"`
}

type Interface struct {
	MAC       string   `json:"mac"`
	MTU       int      `json:"mtu"`
	Addresses []string `json:"addresses"`
	Gateways  []string `json:"gateways"`
}
