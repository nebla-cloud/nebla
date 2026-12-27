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

package servers

import (
	"maps"
	"sync"
	"time"
)

// WaitLog spaces out the log lines of moves that go on waiting.
type WaitLog struct {
	mu sync.Mutex
	at map[int64]time.Time
}

// due reports whether move id's line is due, and if so marks it logged.
func (l *WaitLog) due(id int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	maps.DeleteFunc(l.at, func(_ int64, at time.Time) bool { return time.Since(at) >= moveWarnEvery })
	if _, ok := l.at[id]; ok {
		return false
	}
	if l.at == nil {
		l.at = map[int64]time.Time{}
	}
	l.at[id] = time.Now()
	return true
}
