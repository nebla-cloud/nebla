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

// Package alerts watches servers, nodes and storage, and tells people when one crosses a limit.
package alerts

import (
	"math"
	"strconv"
)

// Metric is what an alert watches.
type Metric string

const (
	ServerCPU        Metric = "server_cpu"
	ServerMemory     Metric = "server_memory"
	ServerNetworkIn  Metric = "server_network_in"
	ServerNetworkOut Metric = "server_network_out"
	ServerDiskRead   Metric = "server_disk_read"
	ServerDiskWrite  Metric = "server_disk_write"
	ServerDiskFull   Metric = "server_disk_full"
	NodeCPU          Metric = "node_cpu"
	NodeMemory       Metric = "node_memory"
	StorageFull      Metric = "storage_full"
)

// Lasts reports whether the limit has to be crossed for some time before the alert triggers.
func (m Metric) Lasts() bool { return m != ServerDiskFull && m != StorageFull }

// Panel reports whether the metric belongs to the panel's own alerts rather than a project's.
func (m Metric) Panel() bool { return m == NodeCPU || m == NodeMemory || m == StorageFull }

// Unit is the unit of the limit; MB/s counts 10^6 bytes.
func (m Metric) Unit() string {
	switch m {
	case ServerNetworkIn, ServerNetworkOut:
		return "Mbit/s"
	case ServerDiskRead, ServerDiskWrite:
		return "MB/s"
	}
	return "%"
}

// Format writes a value with its unit, to one decimal.
func (m Metric) Format(v float64) string {
	n := strconv.FormatFloat(math.Round(v*10)/10, 'f', -1, 64)
	if m.Unit() == "%" {
		return n + "%"
	}
	return n + " " + m.Unit()
}

// label names the metric in emails.
func (m Metric) label() string {
	switch m {
	case ServerCPU, NodeCPU:
		return "CPU"
	case ServerMemory, NodeMemory:
		return "Memory"
	case ServerNetworkIn:
		return "Incoming traffic"
	case ServerNetworkOut:
		return "Outgoing traffic"
	case ServerDiskRead:
		return "Disk read"
	case ServerDiskWrite:
		return "Disk write"
	case ServerDiskFull:
		return "Disk usage"
	case StorageFull:
		return "Storage usage"
	}
	return string(m)
}

// noun is what the metric measures.
func (m Metric) noun() string {
	switch m {
	case NodeCPU, NodeMemory:
		return "node"
	case StorageFull:
		return "storage"
	}
	return "server"
}

// prefix starts the key of every target the metric can watch.
func (m Metric) prefix() string { return m.noun() + ":" }
