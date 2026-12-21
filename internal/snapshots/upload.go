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

package snapshots

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/action"
	"github.com/nebla-cloud/nebla/internal/ent/snapshot"
	"github.com/nebla-cloud/nebla/internal/servers"
)

const (
	// MaxChunk is the most one upload PUT may carry.
	MaxChunk = 64 << 20

	// UploadIdle is how long an upload may go without a byte before it is failed.
	UploadIdle = 5 * time.Minute

	// Upload states.
	UploadWaiting    = "waiting"
	UploadReceiving  = "receiving"
	UploadProcessing = "processing"
	UploadClosed     = "closed"

	// seenEvery spaces the import_upload_seen_at writes.
	seenEvery = 10 * time.Second
	// keepOutcome is how long a finished session stays in memory: a failed one until its job has surely failed the
	// row, so no PUT reopens it in between; a successful one is dropped as soon as the job reads it.
	keepOutcome = time.Hour
	// takeoverWait is how long a PUT waits for the one it replaces to let go of the session.
	takeoverWait = 10 * time.Second
	// feedPiece is how much of a chunk is read and handed on at a time.
	feedPiece = 256 << 10
)

// UploadStatus is where an upload stands.
type UploadStatus struct {
	Offset, Size int64
	// State is waiting (no session yet), receiving, processing (every byte is in) or closed.
	State string
}

// Uploads holds one streaming upload to Proxmox per snapshot that a member is uploading, fed chunk by chunk by PUTs.
// It lives as long as the panel process; its sessions are lost on restart, and the import job then fails them.
type Uploads struct {
	o      WorkerOptions
	idle   time.Duration
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu       sync.Mutex
	closed   bool
	sessions map[int64]*uploadSession
}

// NewUploads returns a manager whose sessions fail after idle without a byte; Close ends them.
func NewUploads(o WorkerOptions, idle time.Duration) *Uploads {
	o.defaults()
	ctx, cancel := context.WithCancel(context.Background())
	return &Uploads{o: o, idle: idle, ctx: ctx, cancel: cancel, sessions: map[int64]*uploadSession{}}
}

// Close ends every session as upload_interrupted and waits for their streams to stop; later uploads are refused.
func (u *Uploads) Close() {
	u.mu.Lock()
	u.closed = true
	all := make([]*uploadSession, 0, len(u.sessions))
	for _, s := range u.sessions {
		all = append(all, s)
	}
	u.mu.Unlock()
	u.cancel()
	for _, s := range all {
		s.interrupt(servers.Failure{Code: actions.CodeUploadInterrupted, Detail: "the panel shut down during the upload"})
	}
	u.wg.Wait()
}

// uploadSession is one snapshot's upload: a pipe that PUTs write into and streamImport reads from.
type uploadSession struct {
	id, projectID, size int64
	// opening is closed once the session is opened or failed to open; openErr is set before.
	opening chan struct{}
	openErr error

	// holdMu guards holder, the one PUT feeding the pipe, and freed, which is closed when holder lets go.
	holdMu sync.Mutex
	holder *putHold
	freed  chan struct{}
	// seen is when import_upload_seen_at was last written; only the holder touches it.
	seen time.Time

	pipe   *feedPipe
	cancel context.CancelFunc
	// ended is closed once the stream has stopped and its outcome is recorded.
	ended chan struct{}

	mu sync.Mutex
	// offset is how many bytes the stream has taken.
	offset int64
	// last is when the stream last took bytes.
	last  time.Time
	timer *time.Timer
	done  bool
	fail  *servers.Failure
}

// errSuperseded is why a PUT's write stops when a newer PUT takes over its session.
var errSuperseded = errors.New("a newer request took over the upload")

// putHold is one PUT's hold on a session.
type putHold struct {
	// abortRead makes the PUT's current and later body reads fail; it doesn't block and may be called repeatedly.
	abortRead func()
	// cancel ends the PUT's writes to the pipe.
	cancel context.CancelCauseFunc
}

// hold makes h the session's holder, waiting up to wait for the current one to let go. It reports whether it did.
func (s *uploadSession) hold(ctx context.Context, h *putHold, wait time.Duration) bool {
	timeout := time.NewTimer(wait)
	defer timeout.Stop()
	for {
		s.holdMu.Lock()
		if s.holder == nil {
			s.holder, s.freed = h, make(chan struct{})
			s.holdMu.Unlock()
			return true
		}
		freed := s.freed
		s.holdMu.Unlock()
		if wait <= 0 {
			return false
		}
		select {
		case <-freed:
		case <-timeout.C:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

// release lets go of the session. No abort of the holder runs after it returns, so the request may end.
func (s *uploadSession) release() {
	s.holdMu.Lock()
	s.holder = nil
	close(s.freed)
	s.holdMu.Unlock()
}

// supersede stops the holder, whether it is reading its body or writing to the pipe.
func (s *uploadSession) supersede() {
	s.holdMu.Lock()
	defer s.holdMu.Unlock()
	if s.holder != nil {
		s.holder.cancel(errSuperseded)
		s.holder.abortRead()
	}
}

// abortRead unblocks a holder waiting for its body. A write needs no help: closing the pipe ends it.
func (s *uploadSession) abortRead() {
	s.holdMu.Lock()
	defer s.holdMu.Unlock()
	if s.holder != nil {
		s.holder.abortRead()
	}
}

// Put feeds body, which starts at offset, into the snapshot's upload. The PUT that completes the file waits for
// Proxmox and returns the outcome. A partial chunk counts: the returned status has the offset to resume from.
//
// abort makes reads of body fail, the blocked one too; it must not block, and is never called once Put has returned.
// It frees a PUT whose client is gone when the client resends or the upload ends. It may be nil.
func (u *Uploads) Put(ctx context.Context, projectID, id, offset int64, body io.Reader, abort func()) (UploadStatus, error) {
	s, err := u.session(ctx, projectID, id)
	if err != nil {
		return UploadStatus{}, err
	}
	if abort == nil {
		abort = func() {}
	}
	wctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	h := &putHold{abortRead: abort, cancel: cancel}
	if !s.hold(ctx, h, 0) {
		st := s.status()
		if st.State != UploadReceiving || offset != st.Offset {
			return st, errOffsetMismatch(st.Offset)
		}
		// A resend from exactly where the holder stands: its client gave up on it, and it may be blocked reading a
		// dead connection. Stop it and take over; the bytes it handed on before it let go count, so the offset is
		// checked again below.
		s.supersede()
		if !s.hold(ctx, h, takeoverWait) {
			if ctx.Err() != nil {
				return s.status(), ctx.Err()
			}
			st := s.status()
			return st, errOffsetMismatch(st.Offset)
		}
	}
	defer s.release()
	st := s.status()
	switch {
	case st.State == UploadProcessing:
		// Every byte is in: a resent last chunk (its PUT timed out while Proxmox settled) learns the offset, and a
		// GET then shows processing.
		return st, errOffsetMismatch(st.Offset)
	case st.State != UploadReceiving:
		return st, errUploadClosed
	case offset != st.Offset:
		return st, errOffsetMismatch(st.Offset)
	}
	return u.feed(ctx, wctx, s, body)
}

// feed copies body into the pipe, at most MaxChunk bytes and never past the file's end. wctx is ctx, ended early when a
// newer PUT takes over.
func (u *Uploads) feed(ctx, wctx context.Context, s *uploadSession, body io.Reader) (UploadStatus, error) {
	start := s.status().Offset
	room := s.size - start
	limit := min(int64(MaxChunk), room)
	// The byte that completes the file is held until the body is known to end there, so a chunk that runs past the
	// end is refused without completing the upload.
	completes := limit == room
	var held []byte
	buf := make([]byte, min(int64(feedPiece), limit+1))
	var read int64
	for read <= limit {
		n, rerr := body.Read(buf[:min(int64(len(buf)), limit+1-read)])
		read += int64(n)
		p := buf[:n]
		over := read > limit
		if over {
			p = p[:int64(n)-(read-limit)]
		}
		if completes && read >= limit && len(p) > 0 {
			held, p = []byte{p[len(p)-1]}, p[:len(p)-1]
		}
		if err := u.write(ctx, wctx, s, p); err != nil {
			return u.writeErr(ctx, wctx, s)
		}
		switch {
		case over && completes:
			return s.status(), invalid("the chunk goes past the end of the %d-byte file", s.size)
		case over:
			return s.status(), invalid("a chunk can be at most %d bytes", MaxChunk)
		case rerr == io.EOF:
			if held != nil {
				if err := u.write(ctx, wctx, s, held); err != nil {
					return u.writeErr(ctx, wctx, s)
				}
			}
			if s.status().Offset < s.size {
				return s.status(), nil
			}
			return u.complete(ctx, s)
		case rerr != nil:
			return u.stopped(wctx, s, rerr)
		}
	}
	return s.status(), nil
}

// write hands p to the stream, counting what it takes, and keeps the session and its row alive.
func (u *Uploads) write(ctx, wctx context.Context, s *uploadSession, p []byte) error {
	if len(p) == 0 {
		return nil
	}
	// The offset moves as Proxmox takes each piece, so a GET or a racing PUT sees it while this write is blocked.
	var now time.Time
	err := s.pipe.write(wctx, p, func(n int) {
		now = time.Now()
		s.mu.Lock()
		s.offset += int64(n)
		s.last = now
		if s.timer != nil {
			s.timer.Reset(u.idle)
		}
		s.mu.Unlock()
	})
	if !now.IsZero() {
		if now.Sub(s.seen) >= seenEvery {
			s.seen = now
			if err := u.o.Ent.Snapshot.UpdateOneID(s.id).SetImportUploadSeenAt(now).Exec(ctx); err != nil {
				u.o.Logger.Debug("upload seen_at not saved", "snapshot_id", s.id, "err", err)
			}
		}
	}
	return err
}

// writeErr is the result of a PUT whose write failed: its own context ended, or the stream stopped and has the outcome.
func (u *Uploads) writeErr(ctx, wctx context.Context, s *uploadSession) (UploadStatus, error) {
	if wctx.Err() != nil {
		return u.stopped(wctx, s, ctx.Err())
	}
	return u.wait(ctx, s)
}

// stopped is the result of a PUT that ended before its body did. err is what it saw itself; a failed upload or a newer
// PUT explains it better, since both make its reads fail.
func (u *Uploads) stopped(wctx context.Context, s *uploadSession, err error) (UploadStatus, error) {
	s.mu.Lock()
	f := s.fail
	s.mu.Unlock()
	st := s.status()
	switch {
	case f != nil:
		return st, failureErr(*f)
	case errors.Is(context.Cause(wctx), errSuperseded):
		return st, errOffsetMismatch(st.Offset)
	}
	return st, err
}

// complete closes the pipe once every byte is in and waits for Proxmox and the checksum.
func (u *Uploads) complete(ctx context.Context, s *uploadSession) (UploadStatus, error) {
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()
	s.pipe.close(nil)
	return u.wait(ctx, s)
}

// wait returns the stream's outcome once it has stopped.
func (u *Uploads) wait(ctx context.Context, s *uploadSession) (UploadStatus, error) {
	select {
	case <-s.ended:
	case <-ctx.Done():
		return u.stopped(ctx, s, ctx.Err())
	}
	s.mu.Lock()
	f := s.fail
	s.mu.Unlock()
	if f != nil {
		return s.status(), failureErr(*f)
	}
	return s.status(), nil
}

// Status reports where the snapshot's upload stands. Without a session, a row whose volume is already named lost
// its session to a panel restart: it is closed, and the import job is told.
func (u *Uploads) Status(ctx context.Context, projectID, id int64) (UploadStatus, error) {
	for {
		if s := u.lookup(id); s != nil {
			select {
			case <-s.opening:
			case <-ctx.Done():
				return UploadStatus{}, ctx.Err()
			}
			switch {
			case s.openErr != nil:
				// The opener failed and is forgotten.
				continue
			case s.projectID != projectID:
				return UploadStatus{}, errNotFound
			}
			return s.status(), nil
		}
		row, err := u.row(ctx, projectID, id)
		if err != nil {
			return UploadStatus{}, err
		}
		st := UploadStatus{Size: *row.ImportUploadSize, State: UploadClosed}
		switch {
		case row.Status != snapshot.StatusCreating:
		case row.Step >= importStepTransfer:
			st.Offset, st.State = st.Size, UploadProcessing
		case row.ImportVolid == nil:
			st.State = UploadWaiting
		default:
			if !u.addFailed(row, lostSession) {
				// A PUT began opening the upload after the lookup, and named the volume.
				continue
			}
		}
		return st, nil
	}
}

// lostSession is the outcome of an upload whose session a panel restart lost.
var lostSession = servers.Failure{Code: actions.CodeUploadInterrupted, Detail: "the panel restarted during the upload"}

// addFailed registers a session that has already failed, which tells the job and refuses later PUTs. It reports false
// when the snapshot has a session.
func (u *Uploads) addFailed(row *ent.Snapshot, f servers.Failure) bool {
	s := &uploadSession{id: row.ID, projectID: row.ProjectID, opening: make(chan struct{})}
	s.failOpen(*row.ImportUploadSize, f)
	close(s.opening)
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.sessions[s.id] != nil {
		return false
	}
	u.sessions[s.id] = s
	u.forgetLater(s)
	return true
}

// failOpen makes a session that is still opening one that has failed without a stream.
func (s *uploadSession) failOpen(size int64, f servers.Failure) {
	s.size, s.fail, s.ended = size, &f, make(chan struct{})
	close(s.ended)
}

// Cancel fails the snapshot's upload as upload_cancelled. An upload whose bytes are all in can no longer be cancelled.
func (u *Uploads) Cancel(ctx context.Context, projectID, id int64) error {
	f := servers.Failure{Code: actions.CodeUploadCancelled, Detail: "the member cancelled the upload"}
	for {
		if s := u.lookup(id); s != nil {
			select {
			case <-s.opening:
			case <-ctx.Done():
				return ctx.Err()
			}
			// Only an opened session has a verified project; another project's failed attempt is forgotten.
			if s.openErr != nil {
				continue
			}
			if s.projectID != projectID {
				return errNotFound
			}
			if !s.interrupt(f) && !s.failed() {
				return errUploadClosed
			}
			return nil
		}
		row, err := u.row(ctx, projectID, id)
		if err != nil {
			return err
		}
		if row.Status != snapshot.StatusCreating || row.Step >= importStepTransfer {
			return errUploadClosed
		}
		// No PUT came yet: a failed session tells the job and refuses later PUTs.
		if u.addFailed(row, f) {
			return nil
		}
	}
}

// outcome is what the import job needs: done once the file is stored and its checksum saved, fail once the upload
// failed, alive while a session is still receiving or storing. Reading a success drops the session.
func (u *Uploads) outcome(id int64) (done bool, fail *servers.Failure, alive bool) {
	s := u.lookup(id)
	if s == nil {
		return false, nil, false
	}
	select {
	case <-s.opening:
		if s.openErr != nil {
			return false, nil, false
		}
	default:
		return false, nil, true
	}
	s.mu.Lock()
	done = s.done
	if s.fail != nil {
		f := *s.fail
		fail = &f
	}
	s.mu.Unlock()
	if done {
		u.forget(s)
	}
	return done, fail, !done && fail == nil
}

func (u *Uploads) lookup(id int64) *uploadSession {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.sessions[id]
}

func (u *Uploads) forget(s *uploadSession) {
	u.mu.Lock()
	if u.sessions[s.id] == s {
		delete(u.sessions, s.id)
	}
	u.mu.Unlock()
}

func (u *Uploads) forgetLater(s *uploadSession) {
	time.AfterFunc(keepOutcome, func() { u.forget(s) })
}

// row is the project's upload snapshot.
func (u *Uploads) row(ctx context.Context, projectID, id int64) (*ent.Snapshot, error) {
	row, err := u.o.Ent.Snapshot.Query().
		Where(snapshot.ID(id), snapshot.ProjectID(projectID), snapshot.ImportUploadSizeNotNil()).Only(ctx)
	return row, notFound(err)
}

// session returns the snapshot's session, opening it on the first PUT.
func (u *Uploads) session(ctx context.Context, projectID, id int64) (*uploadSession, error) {
	for {
		u.mu.Lock()
		if u.closed {
			u.mu.Unlock()
			return nil, errUploadsStopped
		}
		s := u.sessions[id]
		if s == nil {
			s = &uploadSession{id: id, projectID: projectID, opening: make(chan struct{})}
			u.sessions[id] = s
			u.mu.Unlock()
			s.openErr = u.open(ctx, s)
			if s.openErr != nil {
				u.forget(s)
			}
			close(s.opening)
			return s, s.openErr
		}
		u.mu.Unlock()
		select {
		case <-s.opening:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		// The placeholder has whatever project its opener claimed; opening it verifies that, so only an opened
		// session can say the caller is foreign.
		if s.openErr == nil {
			if s.projectID != projectID {
				return nil, errNotFound
			}
			return s, nil
		}
		// The opener failed; try again as the opener.
	}
}

// open names the import volume and starts the stream to Proxmox, which reads from the session's pipe.
func (u *Uploads) open(ctx context.Context, s *uploadSession) error {
	row, err := u.row(ctx, s.projectID, s.id)
	if err != nil {
		return err
	}
	switch {
	case row.Status == snapshot.StatusCreating && row.Step >= importStepTransfer:
		return errOffsetMismatch(*row.ImportUploadSize)
	case row.Status != snapshot.StatusCreating:
		return errUploadClosed
	case row.ImportVolid != nil:
		// A session named the volume and was lost with a panel restart: the upload can't resume, and the failed
		// session has the import job fail it and delete the volume on its next wake.
		s.failOpen(*row.ImportUploadSize, lostSession)
		u.forgetLater(s)
		return nil
	case row.ImportNode == nil:
		return errUploadNotReady
	}
	actionID, err := u.o.Ent.Action.Query().Where(ActionsOf(row.ProjectID, row.ID), action.Command(KindImportSnapshot)).FirstID(ctx)
	if err != nil {
		return err
	}
	pc, err := u.o.pveFor(ctx, row.LocationID)
	if err != nil {
		return err
	}
	log := u.o.Logger.With("snapshot_id", row.ID, "action_id", actionID)
	j := &importJob{create: create{o: &u.o, row: row, actionID: actionID, log: log, pc: pc}}
	// Once the volume is named the upload must open, or it counts as lost: a client that goes away now doesn't stop it.
	if err := j.nameVolume(context.WithoutCancel(ctx)); err != nil {
		return err
	}
	row = j.row
	s.size = *row.ImportUploadSize
	s.pipe = newFeedPipe()
	s.ended = make(chan struct{})
	s.last = time.Now()
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return errUploadsStopped
	}
	u.wg.Add(1)
	var sctx context.Context
	sctx, s.cancel = context.WithCancel(u.ctx)
	u.mu.Unlock()
	s.mu.Lock()
	s.timer = time.AfterFunc(u.idle, func() { u.expire(s) })
	s.mu.Unlock()
	go func() {
		defer u.wg.Done()
		defer s.cancel()
		progress := func(pct int) {
			if err := actions.Progress(sctx, u.o.Ent, actionID, pct); err != nil {
				log.Debug("upload progress not saved", "err", err)
			}
		}
		sum, err := streamImport(sctx, pc, *row.ImportNode, *row.ImportVolid, row.ImportFormat, row.ImportChecksum, s.pipe, s.size, progress)
		if err == nil {
			err = u.saveTransfer(sctx, row.ID, sum)
		}
		if err == nil {
			log.Info("uploaded image stored", "bytes", s.size)
		}
		// Unblock a PUT still writing; a completed upload closed the pipe already.
		s.pipe.close(errStreamStopped)
		s.end(err)
		u.forgetLater(s)
	}()
	return nil
}

// saveTransfer records the stored file's checksum and the transfer step, as the import job's transfer does.
func (u *Uploads) saveTransfer(ctx context.Context, id int64, sum string) error {
	n, err := u.o.Ent.Snapshot.Update().
		Where(snapshot.ID(id), snapshot.StatusEQ(snapshot.StatusCreating), snapshot.StepLT(importStepTransfer)).
		SetImportChecksum(sum).SetStep(importStepTransfer).ClearUpid().Save(ctx)
	if err == nil && n == 0 {
		err = errors.New("the snapshot changed during the upload")
	}
	return err
}

// expire fails a session that went idle; a byte that arrived as the timer fired keeps it alive.
func (u *Uploads) expire(s *uploadSession) {
	s.mu.Lock()
	quiet := time.Since(s.last) >= u.idle
	s.mu.Unlock()
	if quiet {
		s.interrupt(servers.Failure{Code: actions.CodeUploadInterrupted, Detail: fmt.Sprintf("no bytes arrived for %s", u.idle)})
	}
}

// interrupt fails a session that is still receiving and stops its stream. It reports whether it did.
func (s *uploadSession) interrupt(f servers.Failure) bool {
	select {
	case <-s.opening:
	default:
		return false
	}
	if s.openErr != nil || s.pipe == nil {
		return false
	}
	s.mu.Lock()
	ok := s.fail == nil && !s.done && s.offset < s.size
	if ok {
		s.fail = &f
		s.timer.Stop()
	}
	s.mu.Unlock()
	if ok {
		s.pipe.close(errors.New(f.Detail))
		s.cancel()
		s.abortRead()
	}
	return ok
}

func (s *uploadSession) failed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fail != nil
}

// end records the stream's result; a failure recorded first (idle, cancel, shutdown) stays.
func (s *uploadSession) end(err error) {
	s.mu.Lock()
	s.timer.Stop()
	switch {
	case s.fail != nil:
	case err == nil:
		s.done = true
	default:
		f := streamFailure(err)
		s.fail = &f
	}
	s.mu.Unlock()
	close(s.ended)
}

func (s *uploadSession) status() UploadStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := UploadStatus{Offset: s.offset, Size: s.size, State: UploadReceiving}
	switch {
	case s.fail != nil:
		st.State = UploadClosed
	case s.done || s.offset >= s.size:
		st.State = UploadProcessing
	}
	return st
}

// streamFailure is the outcome of a stream that failed on its own: the file's own faults keep their code, the
// panel stopping is an interruption, anything else is Proxmox failing to store the file.
func streamFailure(err error) servers.Failure {
	f := servers.Classify(err)
	switch {
	case f.Code == actions.CodeImageInvalid || f.Code == actions.CodeChecksumMismatch:
		return f
	case errors.Is(err, context.Canceled):
		return servers.Failure{Code: actions.CodeUploadInterrupted, Detail: "the panel shut down during the upload"}
	}
	return servers.Failure{Code: actions.CodeUploadFailed, Detail: err.Error()}
}

// failureErr is the API error a PUT returns for a failed upload. The file's own faults say what is wrong with it;
// the rest use the member-facing message, since their detail is for admins.
func failureErr(f servers.Failure) error {
	switch f.Code {
	case actions.CodeImageInvalid, actions.CodeChecksumMismatch:
		return apierr.New(http.StatusUnprocessableEntity, f.Code, f.Detail)
	case actions.CodeUploadFailed:
		return apierr.New(http.StatusBadGateway, f.Code, actions.Message(KindImportSnapshot, f.Code))
	}
	return apierr.New(http.StatusGone, f.Code, actions.Message(KindImportSnapshot, f.Code))
}

var errStreamStopped = errors.New("the upload stream stopped")

// feedPipe is a synchronous pipe like io.Pipe whose writes also end with their context, so a PUT whose client is
// gone returns without closing the stream. A write reports each piece the reader takes.
type feedPipe struct {
	wr   chan []byte
	rd   chan int
	once sync.Once
	done chan struct{}
	err  error
}

func newFeedPipe() *feedPipe {
	return &feedPipe{wr: make(chan []byte), rd: make(chan int), done: make(chan struct{})}
}

func (p *feedPipe) Read(b []byte) (int, error) {
	select {
	case <-p.done:
		return 0, p.readErr()
	default:
	}
	select {
	case w := <-p.wr:
		n := copy(b, w)
		p.rd <- n
		return n, nil
	case <-p.done:
		return 0, p.readErr()
	}
}

func (p *feedPipe) write(ctx context.Context, b []byte, took func(n int)) error {
	for len(b) > 0 {
		select {
		case <-p.done:
			return p.writeErr()
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		select {
		case p.wr <- b:
			m := <-p.rd
			b = b[m:]
			if m > 0 {
				took(m)
			}
		case <-p.done:
			return p.writeErr()
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// close ends the pipe: the reader gets err, or io.EOF when nil, and writers get err, or io.ErrClosedPipe. The first
// close wins.
func (p *feedPipe) close(err error) {
	p.once.Do(func() {
		p.err = err
		close(p.done)
	})
}

func (p *feedPipe) readErr() error {
	if p.err == nil {
		return io.EOF
	}
	return p.err
}

func (p *feedPipe) writeErr() error {
	if p.err == nil {
		return io.ErrClosedPipe
	}
	return p.err
}
