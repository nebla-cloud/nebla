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

package alerts

import "time"

const (
	// recoverAfter is how long a value stays under the limit before the alert recovers.
	recoverAfter = 5 * time.Minute
	// maxGap is the longest time between two readings that still counts as continuous.
	maxGap = 3 * time.Minute
	// slack lets a check that runs slightly early still complete the time.
	slack = 10 * time.Second
	// fullMargin is how many points under the limit a disk or storage has to fall to recover, or half of a limit under 4.
	fullMargin = 2.0
)

// Rule is the part of an alert that decides when it triggers.
type Rule struct {
	Metric Metric
	Limit  int
	For    time.Duration
}

type Phase string

const (
	OK      Phase = "ok"
	Pending Phase = "pending" // over the limit, not for long enough yet
	Active  Phase = "active"
)

// State is what is remembered about one target between readings.
type State struct {
	Phase           Phase
	Since, LastSeen time.Time
	UnderSince      *time.Time // while active: when it last went under the limit
	Value           float64
}

type Change int

const (
	None Change = iota
	Triggered
	Recovered
)

// Step applies one reading. A nil value is a missing reading and changes nothing.
func Step(r Rule, s State, value *float64, at time.Time) (State, Change) {
	if value == nil {
		return s, None
	}
	gap := s.Phase != OK && at.Sub(s.LastSeen) > maxGap
	s.LastSeen, s.Value = at, *value
	over := *value > float64(r.Limit)

	if s.Phase == Active {
		if !r.Metric.Lasts() {
			if limit := float64(r.Limit); *value > limit-min(fullMargin, limit/2) {
				return s, None
			}
			return State{Phase: OK, LastSeen: at, Value: *value}, Recovered
		}
		switch {
		case over:
			s.UnderSince = nil
		case s.UnderSince == nil || gap:
			s.UnderSince = &at
		case at.Sub(*s.UnderSince) >= recoverAfter-slack:
			return State{Phase: OK, LastSeen: at, Value: *value}, Recovered
		}
		return s, None
	}

	if !over {
		return State{Phase: OK, LastSeen: at, Value: *value}, None
	}
	if s.Phase != Pending || gap {
		s.Phase, s.Since = Pending, at
	}
	if !r.Metric.Lasts() || at.Sub(s.Since) >= r.For-slack {
		s.Phase = Active
		return s, Triggered
	}
	return s, None
}

// Rate is the change per second between two counter readings, nil when it can't be known.
func Rate(prev, cur *float64, prevUptime, uptime int64, elapsed time.Duration) *float64 {
	if prev == nil || cur == nil || *cur < *prev || uptime < prevUptime || elapsed <= 0 {
		return nil
	}
	return new((*cur - *prev) / elapsed.Seconds())
}
