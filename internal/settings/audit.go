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

package settings

import (
	"context"
	"fmt"
	"strconv"
)

// KeyAuditRetentionDays holds how many days audit log entries are kept; 0 keeps them forever.
const KeyAuditRetentionDays = "audit_retention_days"

const (
	defaultAuditRetention = 365
	minAuditRetention     = 30
	maxAuditRetention     = 3650
)

// ValidAuditRetention reports whether days may be saved.
func ValidAuditRetention(days int) bool {
	return days == 0 || (days >= minAuditRetention && days <= maxAuditRetention)
}

// AuditRetentionDays returns the saved value, or the default when unset. An unreadable value is an error, so nothing is
// deleted because of one.
func AuditRetentionDays(ctx context.Context, s *Store) (int, error) {
	v, ok, err := s.Lookup(ctx, KeyAuditRetentionDays)
	if err != nil {
		return 0, err
	}
	if !ok {
		return defaultAuditRetention, nil
	}
	days, err := strconv.Atoi(v)
	if err != nil || !ValidAuditRetention(days) {
		return 0, fmt.Errorf("settings: unusable %s value %q", KeyAuditRetentionDays, v)
	}
	return days, nil
}
