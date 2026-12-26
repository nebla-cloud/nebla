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
