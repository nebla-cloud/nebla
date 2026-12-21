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

package pve

import (
	"context"
	"fmt"
	"io"
	"time"
)

// pveproxy closes a connection that brings no data for 5 seconds, also in the middle of an upload. An upload's source
// can pause for longer (between two chunks, or on a slow download), so the last bytes read are held back and
// trickled out while it is quiet.
const (
	// steadyReserve lasts about half an hour of quiet at steadyDrip per steadyEvery.
	steadyReserve = 64 << 10
	steadyDrip    = 64
	// steadyStart is sent at once. It has to overflow net/http's 4 KB write buffer: until then nothing, not even the
	// request's headers, is on the wire.
	steadyStart = 8 << 10
	steadyEvery = 2 * time.Second
)

type steadyPiece struct {
	b   []byte
	err error
}

// steadySource reads exactly size bytes from a reader and writes them out without long gaps.
type steadySource struct {
	size, got int64
	every     time.Duration
	held      []byte
	eof       bool
	pieces    chan steadyPiece
	free      chan []byte
	stop      chan struct{}
}

func newSteadySource(r io.Reader, size int64, every time.Duration) *steadySource {
	s := &steadySource{size: size, every: every, pieces: make(chan steadyPiece), free: make(chan []byte, 2), stop: make(chan struct{})}
	s.free <- make([]byte, 32<<10)
	s.free <- make([]byte, 32<<10)
	go s.read(r)
	return s
}

// close ends the reading goroutine once its current Read returns.
func (s *steadySource) close() { close(s.stop) }

func (s *steadySource) read(r io.Reader) {
	for {
		var buf []byte
		select {
		case buf = <-s.free:
		case <-s.stop:
			return
		}
		n, err := r.Read(buf)
		select {
		case s.pieces <- steadyPiece{buf[:n], err}:
		case <-s.stop:
			return
		}
		if err != nil {
			return
		}
	}
}

func (s *steadySource) take(p steadyPiece) error {
	s.got += int64(len(p.b))
	if s.got > s.size {
		return fmt.Errorf("upload source is longer than the expected %d bytes", s.size)
	}
	s.held = append(s.held, p.b...)
	switch {
	case p.err == io.EOF && s.got < s.size:
		return fmt.Errorf("upload source ended after %d of %d bytes: %w", s.got, s.size, io.ErrUnexpectedEOF)
	case p.err == io.EOF:
		s.eof = true
	case p.err != nil:
		return p.err
	}
	s.free <- p.b[:cap(p.b)]
	return nil
}

// fill reads the first steadyReserve bytes. The request starts only after it, so there is always something to trickle.
func (s *steadySource) fill(ctx context.Context) error {
	for !s.eof && len(s.held) < steadyReserve {
		select {
		case p := <-s.pieces:
			if err := s.take(p); err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// writeTo writes the source to w, keeping steadyReserve bytes back until the source ends.
func (s *steadySource) writeTo(w io.Writer) error {
	send := func(n int) error {
		if _, err := w.Write(s.held[:n]); err != nil {
			return err
		}
		s.held = s.held[:copy(s.held, s.held[n:])]
		return nil
	}
	if err := send(min(steadyStart, len(s.held))); err != nil {
		return err
	}
	quiet := time.NewTicker(s.every)
	defer quiet.Stop()
	for !s.eof {
		select {
		case p := <-s.pieces:
			if err := s.take(p); err != nil {
				return err
			}
			if over := len(s.held) - steadyReserve; over > 0 {
				if err := send(over); err != nil {
					return err
				}
				quiet.Reset(s.every)
			}
		case <-quiet.C:
			if err := send(min(steadyDrip, len(s.held))); err != nil {
				return err
			}
		case <-s.stop:
			return io.ErrClosedPipe
		}
	}
	return send(len(s.held))
}
