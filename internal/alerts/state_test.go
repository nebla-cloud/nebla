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

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)

// reading is a value some minutes into the test, and the change it should cause.
type reading struct {
	min    int
	value  float64 // -1 is a missing reading
	change Change
}

// every repeats values, one a minute from the given minute, none causing a change.
func every(from, n int, values ...float64) []reading {
	out := make([]reading, n)
	for i := range out {
		out[i] = reading{min: from + i, value: values[i%len(values)]}
	}
	return out
}

func join(parts ...[]reading) []reading {
	var out []reading
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func one(min int, v float64, c Change) []reading { return []reading{{min, v, c}} }

func TestStep(t *testing.T) {
	cpu := Rule{Metric: ServerCPU, Limit: 90, For: 10 * time.Minute}
	disk := Rule{Metric: ServerDiskFull, Limit: 85}
	triggered := join(every(0, 10, 91), one(10, 91, Triggered))
	cases := []struct {
		name  string
		rule  Rule
		in    []reading
		phase Phase
	}{
		{"triggers once after the whole time", cpu, join(triggered, every(11, 20, 91)), Active},
		{"exactly the limit is not over it", cpu, every(0, 30, 90), OK},
		{"one reading under starts the time again", cpu, join(every(0, 9, 91), one(9, 89, None), every(10, 10, 91), one(20, 91, Triggered)), Active},
		{"a 2 minute gap keeps the time", cpu, join(every(0, 4, 91), every(5, 5, 91), one(10, 91, Triggered)), Active},
		{"a 4 minute gap starts the time again", cpu, join(every(0, 4, 91), every(7, 10, 91), one(17, 91, Triggered)), Active},
		{"missing readings also make a gap", cpu, join(every(0, 4, 91), every(4, 3, -1), every(7, 10, 91), one(17, 91, Triggered)), Active},
		{"missing while active changes nothing, then recovers once", cpu,
			join(triggered, every(11, 10, -1), every(21, 5, 50), one(26, 50, Recovered), every(27, 5, 50)), OK},
		{"swinging around the limit stays active", cpu, join(triggered, every(11, 60, 89, 91)), Active},
		{"a gap while recovering needs a fresh 5 minutes", cpu,
			join(triggered, every(11, 5, 50), every(19, 5, 50), one(24, 50, Recovered)), OK},
		{"disk triggers at once and recovers 2 points under", disk,
			join(one(0, 85, None), one(1, 86, Triggered), one(2, 84, None), one(3, 83.1, None), one(4, 83, Recovered)), OK},
		{"a disk limit of 1 can be recovered from", Rule{Metric: StorageFull, Limit: 1},
			join(one(0, 1.2, Triggered), one(1, 0.6, None), one(2, 0.5, Recovered)), OK},
		{"disk has no gap rule", disk, join(one(0, 86, Triggered), one(60, 86, None), one(120, 80, Recovered)), OK},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := State{Phase: OK}
			for _, r := range c.in {
				v := &r.value
				if r.value == -1 {
					v = nil
				}
				var got Change
				if s, got = Step(c.rule, s, v, t0.Add(time.Duration(r.min)*time.Minute)); got != r.change {
					t.Fatalf("minute %d, value %v: change %v, want %v (%+v)", r.min, r.value, got, r.change, s)
				}
			}
			if s.Phase != c.phase {
				t.Errorf("phase %q, want %q", s.Phase, c.phase)
			}
		})
	}
}

// The check runs about once a minute, not exactly.
func TestStepToleratesLateChecks(t *testing.T) {
	r := Rule{Metric: ServerCPU, Limit: 90, For: 5 * time.Minute}
	s, v := State{Phase: OK}, 95.0
	var c Change
	for i := range 6 {
		at := t0.Add(time.Duration(i)*time.Minute + time.Duration(i%2)*-300*time.Millisecond)
		if s, c = Step(r, s, &v, at); (c == Triggered) != (i == 5) {
			t.Fatalf("minute %d: change %v", i, c)
		}
	}
}

func TestStepKeepsTheTimes(t *testing.T) {
	r := Rule{Metric: ServerCPU, Limit: 90, For: 5 * time.Minute}
	s, v := State{Phase: OK}, 95.0
	s, _ = Step(r, s, &v, t0)
	if s.Phase != Pending || !s.Since.Equal(t0) || !s.LastSeen.Equal(t0) || s.Value != 95 {
		t.Fatalf("first = %+v", s)
	}
	if got, _ := Step(r, s, nil, t0.Add(time.Minute)); got != s {
		t.Errorf("a missing reading changed %+v to %+v", s, got)
	}
}

func TestRate(t *testing.T) {
	minute := time.Minute
	cases := []struct {
		name      string
		prev, cur *float64
		pUp, up   int64
		elapsed   time.Duration
		want      *float64
	}{
		{"normal", new(1000.0), new(7000.0), 100, 160, minute, new(100.0)},
		{"idle", new(1000.0), new(1000.0), 100, 160, minute, new(0.0)},
		{"counter went down", new(7000.0), new(1000.0), 100, 160, minute, nil},
		{"restarted", new(1000.0), new(7000.0), 100, 30, minute, nil},
		{"no previous", nil, new(7000.0), 0, 160, minute, nil},
		{"no current", new(1000.0), nil, 100, 160, minute, nil},
		{"no time passed", new(1000.0), new(7000.0), 100, 160, 0, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Rate(c.prev, c.cur, c.pUp, c.up, c.elapsed)
			if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestMetric(t *testing.T) {
	for m, want := range map[Metric]struct {
		lasts, panel bool
		unit         string
	}{
		ServerCPU: {true, false, "%"}, ServerMemory: {true, false, "%"},
		ServerNetworkIn: {true, false, "Mbit/s"}, ServerNetworkOut: {true, false, "Mbit/s"},
		ServerDiskRead: {true, false, "MB/s"}, ServerDiskWrite: {true, false, "MB/s"},
		ServerDiskFull: {false, false, "%"},
		NodeCPU:        {true, true, "%"}, NodeMemory: {true, true, "%"}, StorageFull: {false, true, "%"},
	} {
		if m.Lasts() != want.lasts || m.Panel() != want.panel || m.Unit() != want.unit {
			t.Errorf("%s: lasts %v panel %v unit %q", m, m.Lasts(), m.Panel(), m.Unit())
		}
	}
}

func TestFormat(t *testing.T) {
	for _, c := range []struct {
		m    Metric
		v    float64
		want string
	}{{ServerCPU, 97, "97%"}, {ServerCPU, 97.36, "97.4%"}, {ServerNetworkIn, 120.04, "120 Mbit/s"}, {ServerDiskRead, 5.5, "5.5 MB/s"}} {
		if got := c.m.Format(c.v); got != c.want {
			t.Errorf("%s %v: %q, want %q", c.m, c.v, got, c.want)
		}
	}
}
