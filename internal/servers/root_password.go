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
	"context"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/cloudinit"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/pve"
	"github.com/nebla-cloud/nebla/internal/rescuemode"
)

// RootPassword is the root password a create or rebuild made; the zero value means none was.
type RootPassword struct {
	// Value is "" when the password is emailed instead.
	Value   string
	Emailed bool
}

const redactedPassword = "RootPassword(redacted)"

func (RootPassword) String() string   { return redactedPassword }
func (RootPassword) GoString() string { return redactedPassword }

// Created is what a create made.
type Created struct {
	Server      Server
	Action      actions.Action
	Password    RootPassword
	AppPassword AppPassword
}

// madePassword is a new root password's hash and, when it is to be emailed, its sealed copy.
type madePassword struct {
	RootPassword
	hash   string
	sealed []byte
	userID int64
}

// needsRootPassword reports whether a server with these keys and user data has no other way to log in.
func needsRootPassword(keys []string, userData string) bool {
	return len(keys) == 0 && !cloudinit.SetsLogin(userData)
}

// clearLogin is kept as the hash of a server whose disk is a copy that no new password goes on: first boot turns off any
// root password login the copy carries.
const clearLogin = "clear"

// copiedHash is the hash to keep for a disk copied from a snapshot; hash is the new password's, "" when none was made.
func copiedHash(row *ent.Server, hash string) string {
	if !RebuildSetsPassword(row) {
		return clearLogin
	}
	return hash
}

// RestoredHash is the hash to keep when b is restored onto row.
func RestoredHash(row *ent.Server, b *ent.Backup) string {
	hash := row.RootPasswordHash
	if b.PasswordBooted {
		// The password is on the disk.
		hash = ""
	}
	return copiedHash(row, hash)
}

// setRootLogin puts a kept hash in in; firstBoot is whether the disk has yet to boot under in's instance-id.
func setRootLogin(in *cloudinit.Input, kept string, firstBoot bool) {
	in.RootPasswordHash, in.ClearRootLogin = kept, false
	if kept == clearLogin {
		in.RootPasswordHash, in.ClearRootLogin = "", firstBoot
	}
}

// RebuildSetsPassword reports whether a rebuild of row makes a new root password.
func RebuildSetsPassword(row *ent.Server) bool { return needsRootPassword(row.SSHKeys, row.UserData) }

// makePassword makes a root password, to be emailed to userID unless that is 0 or there is no box to seal it with.
func (s *Service) makePassword(userID int64) (madePassword, error) {
	pw, err := generatePassword()
	if err != nil {
		return madePassword{}, err
	}
	hash, err := rescueHash(pw)
	if err != nil {
		return madePassword{}, err
	}
	if s.o.Box == nil || userID == 0 {
		return madePassword{RootPassword: RootPassword{Value: pw}, hash: hash}, nil
	}
	return madePassword{RootPassword: RootPassword{Emailed: true}, hash: hash, sealed: s.o.Box.Seal([]byte(pw)), userID: userID}, nil
}

// storeMail keeps the sealed password until action actionID has built the server; it does nothing when none is emailed.
func (p madePassword) storeMail(ctx context.Context, etx *ent.Client, serverID, actionID int64) error {
	if !p.Emailed {
		return nil
	}
	return etx.ServerPasswordMail.Create().SetServerID(serverID).SetActionID(actionID).SetUserID(p.userID).SetSealed(p.sealed).Exec(ctx)
}

// BootsInstalled reports whether row's VM boots its installed system, not rescue mode.
func BootsInstalled(row *ent.Server) bool {
	return row.RescueState == rescuemode.Inactive && row.RescueSession == nil
}

// HasBooted reports whether vmid's system runs, or ran until a backup was made; the node says so, as Proxmox's list lags.
func HasBooted(ctx context.Context, pc pve.Client, node string, vmid int) (bool, error) {
	p, err := pc.PowerState(ctx, node, vmid)
	return p == "running" || p == "shutdown", err
}
