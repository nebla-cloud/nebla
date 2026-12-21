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
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/catalog"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/snapshot"
	"github.com/nebla-cloud/nebla/internal/ext"
	"github.com/nebla-cloud/nebla/internal/fetch"
	"github.com/nebla-cloud/nebla/internal/jobs"
	"github.com/nebla-cloud/nebla/internal/projects"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/servers"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// Import steps, saved in snapshots.step once done.
const (
	importStepPick = iota + 1
	importStepTransfer
	importStepAllocate
	importStepCreate
	importStepSize
	importStepTemplate
	importStepFinish
)

var importStepNames = map[int]string{importStepPick: "pick node", importStepTransfer: "download image", importStepAllocate: "allocate vmid",
	importStepCreate: "import disk", importStepSize: "read disk size", importStepTemplate: "convert to template", importStepFinish: "finish"}

// importProgress is the action progress once each step is done; the transfer covers 0 to 80 itself.
var importProgress = map[int]int{importStepPick: 2, importStepTransfer: 80, importStepAllocate: 84, importStepCreate: 92,
	importStepSize: 94, importStepTemplate: 98}

const (
	// importTimeout fits a 20 GB image over a 50 Mbit/s link; jobs.RescueStuckJobsAfter exceeds it.
	importTimeout = 60 * time.Minute
	// maxImportBytes bounds import storage use before the real size is known.
	maxImportBytes = int64(200) << 30
	gib            = int64(1) << 30
	// progressEvery spaces the action progress writes of a transfer.
	progressEvery = 2 * time.Second
)

// ImportSnapshotWorker downloads a disk image from a URL and turns it into a snapshot template VM.
type ImportSnapshotWorker struct {
	river.WorkerDefaults[ImportSnapshotArgs]
	o WorkerOptions
}

func NewImportSnapshotWorker(o WorkerOptions) *ImportSnapshotWorker {
	o.defaults()
	return &ImportSnapshotWorker{o: o}
}

func (*ImportSnapshotWorker) Timeout(*river.Job[ImportSnapshotArgs]) time.Duration {
	return importTimeout
}

func (w *ImportSnapshotWorker) Work(ctx context.Context, job *river.Job[ImportSnapshotArgs]) error {
	a := job.Args
	act, row, ret, stop := w.o.begin(ctx, a.ActionID, a.SnapshotID)
	if stop {
		return ret
	}
	j := &importJob{create: create{o: &w.o, row: row, actionID: a.ActionID,
		log: w.o.Logger.With("snapshot_id", row.ID, "action_id", a.ActionID)}}
	run := func(ctx context.Context) error {
		if j.row.Status != snapshot.StatusCreating {
			return servers.PermanentCode(actions.CodeOrphaned, "%s", jobs.OrphanedMessage)
		}
		err := j.run(ctx)
		var de *downloadErr
		if errors.As(err, &de) && job.Attempt >= servers.MaxAttempts {
			// The attempts are used up: the download failure is the reason, not a generic one.
			return servers.PermanentCode(de.code, "%s", de.Error())
		}
		return err
	}
	return w.o.contract(job.JobRow, "import", act, row.ID, run, j.compensate).Work(ctx)
}

// importJob is one attempt at one imported snapshot; it shares the VM steps of create.
type importJob struct {
	create
}

// downloadErr is a transient failure that becomes permanent under code once the attempts run out.
type downloadErr struct {
	code string
	error
}

func (e *downloadErr) Unwrap() error { return e.error }

func retryDownload(format string, a ...any) error {
	return &downloadErr{actions.CodeDownloadFailed, servers.Transient(format, a...)}
}

func (j *importJob) run(ctx context.Context) error {
	pc, err := j.o.pveFor(ctx, j.row.LocationID)
	if err != nil {
		return servers.StepError("connect to proxmox", err)
	}
	j.pc = pc
	for j.row.Step < importStepFinish {
		n := j.row.Step + 1
		if err := j.do(ctx, n); err != nil {
			var snooze *rivertype.JobSnoozeError
			if errors.As(err, &snooze) {
				return err
			}
			return servers.StepError(importStepNames[n], err)
		}
		if j.o.afterStep != nil {
			j.o.afterStep(n)
		}
		if pct, ok := importProgress[n]; ok {
			if err := actions.Progress(ctx, j.o.Ent, j.actionID, pct); err != nil {
				return err
			}
		}
	}
	return nil
}

func (j *importJob) do(ctx context.Context, n int) error {
	switch n {
	case importStepPick:
		return j.pick(ctx)
	case importStepTransfer:
		return j.transfer(ctx)
	case importStepAllocate:
		return j.allocate(ctx, importStepAllocate)
	case importStepCreate:
		return j.createVM(ctx, importStepAllocate, importStepCreate, j.createOnce)
	case importStepSize:
		return j.size(ctx)
	case importStepTemplate:
		return j.template(ctx, importStepTemplate)
	case importStepFinish:
		return j.finish(ctx)
	}
	return fmt.Errorf("unknown step %d", n)
}

// pick chooses the first online node (by name) that has the import storage and a disk storage for the template.
func (j *importJob) pick(ctx context.Context) error {
	if importModeOf(ctx, j.o.Settings) == fetch.ModeOff {
		return servers.PermanentCode(actions.CodeImportUnavailable, "%s", msgImportOff)
	}
	loc, err := j.o.Catalog.GetLocation(ctx, j.row.LocationID)
	if err != nil {
		return err
	}
	if loc.ImportStorage == "" {
		return servers.PermanentCode(actions.CodeImportUnavailable, "%s", msgNoImportStorage)
	}
	nodes := slices.DeleteFunc(slices.Clone(loc.Nodes), func(n catalog.Node) bool { return !n.Enabled || n.Status != "online" })
	slices.SortFunc(nodes, func(a, b catalog.Node) int { return strings.Compare(a.Name, b.Name) })
	if len(nodes) == 0 {
		// A node may come back; the member reads import_unavailable if none does.
		return &downloadErr{actions.CodeImportUnavailable, servers.Transient("no node is online in this location")}
	}
	var failed error
	for _, n := range nodes {
		list, err := j.pc.Storages(ctx, n.Name)
		if err != nil {
			failed = err
			continue
		}
		if !slices.ContainsFunc(list, func(st pve.Storage) bool { return st.ID == loc.ImportStorage && slices.Contains(st.Content, "import") }) {
			continue
		}
		storage := ResolveStorage(loc, n)
		i := slices.IndexFunc(list, func(st pve.Storage) bool { return st.ID == storage && slices.Contains(st.Content, "images") })
		if i < 0 {
			continue
		}
		node := n.Name
		if list[i].Shared {
			node = ""
		}
		return j.save(ctx, func(u *ent.SnapshotUpdateOne) {
			// boot_key is fixed here so a crash after the create POST can't lose it.
			u.SetImportNode(n.Name).SetStorage(storage).SetNode(node).SetBootKey("scsi0").SetStep(importStepPick)
		})
	}
	if failed != nil {
		return failed
	}
	return servers.PermanentCode(actions.CodeImportUnavailable, "no online node has import storage %s and a disk storage for the template", loc.ImportStorage)
}

// capBytes is the most the download may be: the project's remaining snapshot GB, and never more than maxImportBytes.
func (j *importJob) capBytes(ctx context.Context) (int64, error) {
	return uploadCap(ctx, j.o.Ent, j.row.ProjectID)
}

// importHash is the checksum algorithm the member gave, else sha256.
func importHash(checksum string) (string, hash.Hash) {
	if alg, _, _ := strings.Cut(checksum, ":"); alg == "sha512" {
		return alg, sha512.New()
	}
	return "sha256", sha256.New()
}

// transfer streams the image from its URL into the node's import storage, checking its size and checksum on the way.
func (j *importJob) transfer(ctx context.Context) error {
	if j.row.ImportUploadSize != nil {
		return j.uploadWait(ctx)
	}
	if j.row.ImportURL == nil || j.o.Box == nil {
		return servers.Permanent("the import URL is not available")
	}
	plain, err := j.o.Box.Open(*j.row.ImportURL)
	if err != nil {
		return servers.Permanent("the import URL can't be opened")
	}
	rawURL := string(plain)
	safe := fetch.Redact(rawURL)
	limit, err := j.capBytes(ctx)
	if err != nil {
		return err
	}
	if err := j.nameVolume(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return servers.PermanentCode(actions.CodeDownloadFailed, "the URL can't be used")
	}
	// The client's errors carry the full URL, so none of them is ever formatted.
	resp, err := j.o.fetchClient(importModeOf(ctx, j.o.Settings)).Do(req)
	if err != nil {
		switch {
		case ctx.Err() != nil:
			return transferCtxErr(ctx)
		case errors.Is(err, fetch.ErrForbidden):
			return servers.PermanentCode(actions.CodeImportURLForbidden, "%s points to an address that isn't allowed", safe)
		}
		return retryDownload("couldn't connect to %s", safe)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode >= 400:
		if resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			return retryDownload("the server answered %d (%s)", resp.StatusCode, safe)
		}
		return servers.PermanentCode(actions.CodeDownloadFailed, "the server answered %d (%s)", resp.StatusCode, safe)
	case resp.StatusCode != http.StatusOK:
		return servers.PermanentCode(actions.CodeDownloadFailed, "the server answered %d (%s)", resp.StatusCode, safe)
	case resp.ContentLength < 0:
		// Proxmox refuses uploads of unknown length.
		return servers.PermanentCode(actions.CodeDownloadFailed, "The server didn't say how big the file is.")
	case resp.ContentLength == 0:
		return servers.PermanentCode(actions.CodeDownloadFailed, "The file is empty.")
	case resp.ContentLength > limit:
		return servers.PermanentCode(actions.CodeImageTooLarge, "The file is %d bytes; at most %d GB can be imported.", resp.ContentLength, limit/gib)
	}

	sum, err := streamImport(ctx, j.pc, *j.row.ImportNode, *j.row.ImportVolid, j.row.ImportFormat, j.row.ImportChecksum, resp.Body, resp.ContentLength, func(pct int) {
		if err := actions.Progress(ctx, j.o.Ent, j.actionID, pct); err != nil {
			j.log.Debug("import progress not saved", "err", err)
		}
	})
	var se *sourceErr
	switch {
	case ctx.Err() != nil:
		return transferCtxErr(ctx)
	case errors.As(err, &se):
		return retryDownload("the download from %s stopped after %d of %d bytes", safe, se.n, resp.ContentLength)
	case err != nil:
		return err
	}
	j.log.Info("image imported to storage", "url", safe, "bytes", resp.ContentLength)
	return j.save(ctx, func(u *ent.SnapshotUpdateOne) { u.SetImportChecksum(sum).SetStep(importStepTransfer).ClearUpid() })
}

// uploadPoll is how long the job sleeps between looks at an upload; River's snooze doesn't use up an attempt.
const uploadPoll = 5 * time.Second

// uploadWait waits for a member's upload to reach Proxmox. The upload manager streams the file and saves the transfer
// step itself, so the job only reads its outcome: success returns with the row re-read, a failure goes through the
// job's compensate like any other, and an upload that never started or lost its session to a restart is interrupted.
func (j *importJob) uploadWait(ctx context.Context) error {
	row, err := j.o.Ent.Snapshot.Get(ctx, j.row.ID)
	if err != nil {
		return err
	}
	j.row = row
	if row.Step >= importStepTransfer {
		return nil
	}
	var alive bool
	if up := j.o.Uploads; up != nil {
		done, fail, live := up.outcome(row.ID)
		switch {
		case done:
			// The manager saved the checksum and the step before it reported done.
			if row, err = j.o.Ent.Snapshot.Get(ctx, row.ID); err != nil {
				return err
			}
			j.row = row
			return nil
		case fail != nil:
			return servers.PermanentCode(fail.Code, "%s", fail.Detail)
		}
		alive = live
		if !alive && row.ImportVolid != nil {
			// A panel restart lost the session. It can't be one that is just opening: the manager registers a session
			// before it names the volume, and the row was read before the manager was asked.
			return servers.PermanentCode(lostSession.Code, "%s", lostSession.Detail)
		}
	}
	idle := UploadIdle
	if j.o.Uploads != nil {
		idle = j.o.Uploads.idle
	}
	seen := row.CreatedAt
	if row.ImportUploadSeenAt != nil && row.ImportUploadSeenAt.After(seen) {
		seen = *row.ImportUploadSeenAt
	}
	if alive || time.Since(seen) < idle {
		return river.JobSnooze(uploadPoll)
	}
	return servers.PermanentCode(actions.CodeUploadInterrupted, "The upload stopped. Start it again.")
}

// sourceErr is a failure of the reader an import streams from, as opposed to one of Proxmox or of the file itself;
// n is how many bytes the reader gave before it failed.
type sourceErr struct {
	err error
	n   int64
}

func (e *sourceErr) Error() string { return "import source: " + e.err.Error() }
func (e *sourceErr) Unwrap() error { return e.err }

// streamImport uploads size bytes from r to the node's import storage, refusing a file whose header reaches other files
// on the node and checking its checksum when one is given. It returns the file's alg:hex sum. A failure of r is a
// *sourceErr. It doesn't touch the job row.
func streamImport(ctx context.Context, pc pve.Client, node, volid, format, checksum string, r io.Reader, size int64, progress func(pct int)) (string, error) {
	storage, filename := volidParts(volid)
	alg, h := importHash(checksum)
	// The header check sits between the body and the upload, so a file that reaches other files on the node is
	// refused from its first bytes and the upload is cut off.
	check := newHeaderCheck(io.TeeReader(r, h), format)
	src := &importSource{r: check, size: size, last: time.Now(), progress: progress}
	err := pc.UploadImport(ctx, node, storage, filename, src, size)
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case check.err != nil:
		return "", check.err
	case src.err != nil:
		return "", &sourceErr{err: src.err, n: src.n}
	case err != nil:
		return "", err
	}
	// A file shorter than its header never reached a verdict while streaming.
	if err := check.finish(); err != nil {
		return "", err
	}
	sum := alg + ":" + hex.EncodeToString(h.Sum(nil))
	if checksum != "" && checksum != sum {
		return "", servers.PermanentCode(actions.CodeChecksumMismatch, "the file's checksum is %s; expected %s", sum, checksum)
	}
	return sum, nil
}

// transferCtxErr is the error of a transfer that its context ended: the job's deadline is a permanent failure, since a
// retry would download from zero again; a cancel (shutdown) stays as it is and is retried.
func transferCtxErr(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return servers.PermanentCode(actions.CodeDownloadFailed, "The download took longer than %d minutes. Try a closer mirror.", int(importTimeout.Minutes()))
	}
	return ctx.Err()
}

// nameVolume saves the nonce and import volume id before the upload, so cleanup knows what to delete; a resumed
// transfer keeps them and clears the earlier attempt's file.
func (j *importJob) nameVolume(ctx context.Context) error {
	if j.row.ImportVolid != nil && j.row.Nonce != nil {
		return j.dropVolume(ctx)
	}
	loc, err := j.o.Catalog.GetLocation(ctx, j.row.LocationID)
	if err != nil {
		return err
	}
	if loc.ImportStorage == "" {
		return servers.PermanentCode(actions.CodeImportUnavailable, "%s", msgNoImportStorage)
	}
	nonce := rand.Text()
	volid := loc.ImportStorage + ":import/" + ImportVolumeFile(j.row.ID, nonce, j.row.ImportFormat)
	return j.save(ctx, func(u *ent.SnapshotUpdateOne) { u.SetNonce(nonce).SetImportVolid(volid) })
}

// importVolRE matches the volumes an import job uploads; rand.Text gives upper-case base32 nonces.
var importVolRE = regexp.MustCompile(`^[^:]+:import/nebla-snap-(\d+)-[A-Za-z0-9]+\.(qcow2|raw|vmdk)$`)

// ImportVolumeFile is the file name under import/ that an import job uploads its image to.
func ImportVolumeFile(snapshotID int64, nonce, format string) string {
	return fmt.Sprintf("nebla-snap-%d-%s.%s", snapshotID, nonce, format)
}

// ParseImportVolume returns the snapshot id in the volume id of an uploaded import file, and false for any other volume.
func ParseImportVolume(volid string) (int64, bool) {
	m := importVolRE.FindStringSubmatch(volid)
	if m == nil {
		return 0, false
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	return id, err == nil
}

// volidParts splits <storage>:import/<file> into the storage and the file name.
func volidParts(volid string) (storage, file string) {
	storage, rest, _ := strings.Cut(volid, ":")
	return storage, strings.TrimPrefix(rest, "import/")
}

// dropVolume deletes the import volume when there is one.
func (j *importJob) dropVolume(ctx context.Context) error {
	if j.row.ImportVolid == nil || j.row.ImportNode == nil {
		return nil
	}
	storage, _ := volidParts(*j.row.ImportVolid)
	err := j.pc.DeleteVolume(ctx, *j.row.ImportNode, storage, *j.row.ImportVolid)
	if errors.Is(err, pve.ErrNotFound) {
		return nil
	}
	return err
}

// importSource counts the bytes read and reports progress, 0 to 80 percent, at most once per progressEvery.
type importSource struct {
	r        io.Reader
	size, n  int64
	last     time.Time
	progress func(pct int)
	// err is the first error the body gave other than its end.
	err error
}

func (s *importSource) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	s.n += int64(n)
	if err != nil && err != io.EOF && s.err == nil {
		s.err = err
	}
	if time.Since(s.last) >= progressEvery {
		s.last = time.Now()
		s.progress(int(s.n * 80 / s.size))
	}
	return n, err
}

func (j *importJob) createOnce(ctx context.Context) error {
	vmid := *j.row.Vmid
	if j.row.Upid == nil {
		kv := map[string]string{
			"name":        vmName(j.row.ID),
			"tags":        vmTags(j.row.ID),
			"description": vmDescription(j.row.ID, *j.row.Nonce),
			"ostype":      "l26",
			"scsihw":      "virtio-scsi-single",
			"scsi0":       j.row.Storage + ":0,import-from=" + *j.row.ImportVolid,
			"boot":        "order=scsi0",
			"serial0":     "socket",
			"agent":       "1",
		}
		up, err := j.pc.CreateVM(ctx, *j.row.ImportNode, vmid, kv)
		if err != nil {
			return j.imageErr(err, vmid)
		}
		if j.o.afterCreatePost != nil {
			j.o.afterCreatePost()
		}
		if err := j.save(ctx, func(u *ent.SnapshotUpdateOne) { u.SetUpid(string(up)) }); err != nil {
			return err
		}
	}
	return j.imageErr(waitTask(ctx, j.pc, *j.row.Upid), vmid)
}

// imageErr turns a failed create task, where Proxmox reads the image, into image_invalid. Synchronous refusals
// (permissions, parameters, storage), VMID races and transient errors pass through.
func (j *importJob) imageErr(err error, vmid int) error {
	if err == nil || alreadyExists(err) || lostLock(err, vmid) || pve.IsTransient(err) {
		return err
	}
	var te *pve.TaskError
	if errors.As(err, &te) {
		return servers.PermanentCode(actions.CodeImageInvalid, "Proxmox couldn't import the disk: %v", err)
	}
	return err
}

// size reads the imported disk's virtual size and, with the project locked, reserves its GB.
func (j *importJob) size(ctx context.Context) error {
	vmid := *j.row.Vmid
	v, found, err := findVM(ctx, j.pc, vmid)
	if err != nil {
		return err
	}
	if !found {
		return servers.Permanent("the new VM %d is gone", vmid)
	}
	cfg, err := j.pc.Config(ctx, v.Node, vmid)
	if err != nil {
		return err
	}
	b, ok := servers.DiskBytes(cfg[j.row.BootKey])
	if !ok {
		return servers.PermanentCode(actions.CodeImageInvalid, "the imported disk %s has no size", j.row.BootKey)
	}
	gb := max(1, int((b+gib-1)/gib))
	err = db.WithTx(ctx, j.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
		// ReserveQuota locks the project first, so the check and the size land under one lock.
		if err := j.o.projects.ReserveQuota(ctx, etx, j.row.ProjectID, projects.Usage{SnapshotGB: gb}); err != nil {
			return err
		}
		row, err := etx.Snapshot.UpdateOneID(j.row.ID).SetSizeGB(gb).SetStep(importStepSize).Save(ctx)
		if err != nil {
			return err
		}
		j.row = row
		return nil
	})
	var ae apierr.E
	if errors.As(err, &ae) && ae.Code == actions.CodeQuotaExceeded {
		return servers.PermanentCode(actions.CodeQuotaExceeded, "%s", ae.Msg)
	}
	return err
}

// finish deletes the import volume, forgets the URL and marks the snapshot available.
func (j *importJob) finish(ctx context.Context) error {
	if err := j.dropVolume(ctx); err != nil {
		return err
	}
	err := db.WithTx(ctx, j.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
		row, err := etx.Snapshot.UpdateOneID(j.row.ID).SetStatus(snapshot.StatusAvailable).SetStep(importStepFinish).
			ClearImportURL().ClearImportVolid().ClearUpid().Save(ctx)
		if err != nil {
			return err
		}
		j.row = row
		return actions.Succeed(ctx, etx, j.actionID)
	})
	if err != nil {
		return err
	}
	j.o.publish(ctx, ext.SnapshotCreated, j.row)
	return nil
}

// cleanup destroys our VM and deletes the import volume.
func (j *importJob) cleanup(ctx context.Context) error {
	pc := j.pc
	if pc == nil {
		var err error
		if pc, err = j.o.pveFor(ctx, j.row.LocationID); err != nil {
			return fmt.Errorf("connect to proxmox: %w", err)
		}
		j.pc = pc
	}
	var errs []error
	if j.row.Vmid != nil {
		if err := j.destroy(ctx, pc, *j.row.Vmid); err != nil {
			errs = append(errs, fmt.Errorf("remove vm %d: %w", *j.row.Vmid, err))
		}
	}
	if err := j.dropVolume(ctx); err != nil {
		errs = append(errs, fmt.Errorf("delete import volume: %w", err))
	}
	return errors.Join(errs...)
}

// compensate removes what the job made and leaves the row in error: the member sees the failure on the action,
// and deleting the snapshot frees its quota. The URL goes either way; what cleanup couldn't remove stays for a retry.
func (j *importJob) compensate(ctx context.Context, f servers.Failure) error {
	row, err := j.o.Ent.Snapshot.Get(ctx, j.row.ID)
	if ent.IsNotFound(err) {
		return failAction(ctx, j.o.Ent, j.actionID, f)
	}
	if err != nil {
		return err
	}
	j.row = row
	cerr := j.cleanup(ctx)
	if cerr != nil {
		j.log.Error("import cleanup did not finish", "err", cerr)
		f.Detail += "; cleanup incomplete: " + cerr.Error()
	}
	return db.WithTx(ctx, j.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
		u := etx.Snapshot.UpdateOneID(row.ID).SetStatus(snapshot.StatusError).ClearImportURL().ClearUpid().SetSizeGB(0)
		if cerr == nil {
			u.ClearVmid().ClearImportVolid().ClearNonce()
		}
		if err := u.Exec(ctx); err != nil {
			return err
		}
		return actions.Fail(ctx, etx, j.actionID, f.Code, f.Detail)
	})
}

// retryImportCleanup finishes an error row's cleanup; the row itself stays so the member sees why it failed.
func retryImportCleanup(ctx context.Context, o WorkerOptions, row *ent.Snapshot, pc pve.Client) error {
	if row.Vmid == nil && row.ImportVolid == nil {
		return nil
	}
	row, err := claimRetry(ctx, o, row)
	if err != nil || row == nil {
		return err
	}
	j := &importJob{create: create{o: &o, row: row, log: o.Logger.With("snapshot_id", row.ID), pc: pc}}
	if err := j.cleanup(ctx); err != nil {
		return err
	}
	return o.Ent.Snapshot.UpdateOneID(row.ID).ClearVmid().ClearImportVolid().ClearNonce().ClearUpid().Exec(ctx)
}
