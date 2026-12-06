// Copyright (C) 2026 The Nebla contributors
// SPDX-License-Identifier: Apache-2.0

package nebla

// Ptr returns a pointer to v.
func Ptr[T any](v T) *T { return &v }

// mapSlice converts ws with f, keeping a nil slice nil and an empty one empty so
// the JSON output distinguishes null from [].
func mapSlice[W, T any](ws []W, f func(W) T) []T {
	if ws == nil {
		return nil
	}
	out := make([]T, 0, len(ws))
	for _, w := range ws {
		out = append(out, f(w))
	}
	return out
}
