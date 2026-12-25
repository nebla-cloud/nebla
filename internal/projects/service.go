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

// Package projects manages projects, members, invites, API tokens and quotas.
package projects

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/audit"
	"github.com/nebla-cloud/nebla/internal/auth"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/ent/apitoken"
	"github.com/nebla-cloud/nebla/internal/ent/invite"
	"github.com/nebla-cloud/nebla/internal/ent/project"
	"github.com/nebla-cloud/nebla/internal/ent/projectmember"
	"github.com/nebla-cloud/nebla/internal/ent/user"
	"github.com/nebla-cloud/nebla/internal/mail"
)

const (
	RoleOwner    = "owner"
	RoleAdmin    = "admin"
	RoleMember   = "member"
	RoleReadOnly = "read_only"

	InviteTTL = 7 * 24 * time.Hour
)

var roles = []string{RoleOwner, RoleAdmin, RoleMember, RoleReadOnly}

// managers may change members, invites and tokens.
var managers = []string{RoleOwner, RoleAdmin}

var (
	errNotFound  = apierr.New(http.StatusNotFound, "not_found", "not found")
	errForbidden = apierr.New(http.StatusForbidden, "forbidden", "insufficient project role")
	errLastOwner = apierr.New(http.StatusConflict, "last_owner", "a project needs at least one owner")
)

// HasServersFunc reports whether a project still owns servers, volumes or snapshots; their packages supply it.
type HasServersFunc func(ctx context.Context, db *ent.Client, projectID int64) (bool, error)

// UsageFunc returns a project's live usage, read through tx so it sees the caller's writes.
type UsageFunc func(ctx context.Context, tx *ent.Client, projectID int64) (Usage, error)

// Hooks let later packages plug server counts into projects; nil fields use the defaults.
type Hooks struct {
	// HasServers defaults to always empty.
	HasServers HasServersFunc
	// Usage defaults to zero usage.
	Usage UsageFunc
}

type Options struct {
	Auth    *auth.Service
	Mail    mail.Sender
	BaseURL string
	Logger  *slog.Logger
	// DefaultQuota is applied to projects created by non-admins; zero fields are unlimited.
	DefaultQuota Quota
	// MaxOwnedProjects caps projects a non-admin owns; 0 is unlimited.
	MaxOwnedProjects int
	Hooks
}

type Service struct {
	db   *ent.Client
	opts Options
}

func New(db *ent.Client, opts Options) *Service {
	if opts.Mail == nil {
		opts.Mail = mail.Noop{}
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.HasServers == nil {
		opts.HasServers = func(context.Context, *ent.Client, int64) (bool, error) { return false, nil }
	}
	if opts.Usage == nil {
		opts.Usage = func(context.Context, *ent.Client, int64) (Usage, error) { return Usage{}, nil }
	}
	return &Service{db: db, opts: opts}
}

type Project struct {
	ID        int64
	Name      string
	Role      string
	Quota     Quota
	Usage     Usage
	CreatedAt time.Time
}

type Member struct {
	UserID int64
	Email  string
	Name   string
	Role   string
}

type Token struct {
	ID         int64
	Name       string
	Permission string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	CreatedBy  *int64
}

func toProject(p *ent.Project, role string) Project {
	return Project{ID: p.ID, Name: p.Name, Role: role, Quota: quotaOf(p), CreatedAt: p.CreatedAt}
}

func toMember(m *ent.ProjectMember) Member {
	out := Member{UserID: m.UserID, Role: m.Role}
	if u := m.Edges.User; u != nil {
		out.Email, out.Name = u.Email, u.Name
	}
	return out
}

func validName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return "", apierr.New(http.StatusUnprocessableEntity, "invalid_input", "name must be 1-100 characters")
	}
	return name, nil
}

func validRole(r string) error {
	if !slices.Contains(roles, r) {
		return apierr.New(http.StatusUnprocessableEntity, "invalid_input", "role must be owner, admin, member or read_only")
	}
	return nil
}

// withTx opens a tx on db, or runs fn on db directly when db is already tx-bound.
func withTx(ctx context.Context, db *ent.Client, fn func(tx *ent.Client) error) error {
	tx, err := db.Tx(ctx)
	if errors.Is(err, ent.ErrTxStarted) {
		return fn(db)
	}
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx.Client()); err != nil {
		return err
	}
	return tx.Commit()
}

// Role returns the user's role in a project, or not_found when they aren't a member.
func (s *Service) Role(ctx context.Context, userID, projectID int64) (string, error) {
	return roleIn(ctx, s.db, userID, projectID)
}

func roleIn(ctx context.Context, db *ent.Client, userID, projectID int64) (string, error) {
	m, err := db.ProjectMember.Query().
		Where(projectmember.ProjectID(projectID), projectmember.UserID(userID)).Only(ctx)
	if ent.IsNotFound(err) {
		return "", errNotFound
	}
	if err != nil {
		return "", err
	}
	return m.Role, nil
}

func (s *Service) require(ctx context.Context, userID, projectID int64, allowed ...string) (string, error) {
	r, err := s.Role(ctx, userID, projectID)
	if err != nil {
		return "", err
	}
	if !slices.Contains(allowed, r) {
		return "", errForbidden
	}
	return r, nil
}

// RequireOwner fails unless userID owns the project: not_found for people outside it, forbidden for other members.
func (s *Service) RequireOwner(ctx context.Context, userID, projectID int64) error {
	_, err := s.require(ctx, userID, projectID, RoleOwner)
	return err
}

// Create makes a project owned by userID; non-admins get DefaultQuota and a cap on projects they created.
func (s *Service) Create(ctx context.Context, userID int64, isAdmin bool, name string) (Project, error) {
	name, err := validName(name)
	if err != nil {
		return Project{}, err
	}
	var p *ent.Project
	err = withTx(ctx, s.db, func(tx *ent.Client) error {
		c := tx.Project.Create().SetName(name).SetCreatedBy(userID)
		if !isAdmin {
			if s.opts.MaxOwnedProjects > 0 {
				// Lock the user row so concurrent creates cannot pass the cap together.
				if _, err := tx.User.Query().Where(user.ID(userID)).ForUpdate().Only(ctx); err != nil {
					return err
				}
				n, err := tx.Project.Query().Where(project.CreatedBy(userID)).Count(ctx)
				if err != nil {
					return err
				}
				if n >= s.opts.MaxOwnedProjects {
					return apierr.New(http.StatusUnprocessableEntity, "quota_exceeded", "project limit reached")
				}
			}
			q := s.opts.DefaultQuota
			c.SetMaxServers(q.MaxServers).SetMaxVcpu(q.MaxVCPU).SetMaxMemoryMB(q.MaxMemoryMB).SetMaxDiskGB(q.MaxDiskGB).SetMaxIps(q.MaxIPs).
				SetMaxVolumes(q.MaxVolumes).SetMaxVolumeGB(q.MaxVolumeGB).SetMaxBackups(q.MaxBackups).SetMaxNetworks(q.MaxNetworks).SetMaxSnapshots(q.MaxSnapshots).SetMaxSnapshotGB(q.MaxSnapshotGB)
		}
		if p, err = c.Save(ctx); err != nil {
			return err
		}
		if err := tx.ProjectMember.Create().SetProjectID(p.ID).SetUserID(userID).SetRole(RoleOwner).Exec(ctx); err != nil {
			return err
		}
		return audit.RecordChange(ctx, tx, audit.ProjectCreate, p.ID, audit.Resource{Type: "project", ID: p.ID, Name: p.Name})
	})
	if err != nil {
		return Project{}, err
	}
	return toProject(p, RoleOwner), nil
}

func (s *Service) List(ctx context.Context, userID int64) ([]Project, error) {
	ms, err := s.db.ProjectMember.Query().Where(projectmember.UserID(userID)).
		WithProject().Order(projectmember.ByProjectID()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Project, len(ms))
	for i, m := range ms {
		out[i] = toProject(m.Edges.Project, m.Role)
		if out[i].Usage, err = s.opts.Usage(ctx, s.db, m.ProjectID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Service) Get(ctx context.Context, userID, projectID int64) (Project, error) {
	r, err := s.Role(ctx, userID, projectID)
	if err != nil {
		return Project{}, err
	}
	p, err := s.db.Project.Get(ctx, projectID)
	if err != nil {
		return Project{}, notFound(err)
	}
	out := toProject(p, r)
	if out.Usage, err = s.opts.Usage(ctx, s.db, projectID); err != nil {
		return Project{}, err
	}
	return out, nil
}

func (s *Service) Rename(ctx context.Context, userID, projectID int64, name string) (Project, error) {
	r, err := s.require(ctx, userID, projectID, managers...)
	if err != nil {
		return Project{}, err
	}
	if name, err = validName(name); err != nil {
		return Project{}, err
	}
	var p *ent.Project
	err = withTx(ctx, s.db, func(tx *ent.Client) error {
		old, err := lockProject(ctx, tx, projectID)
		if err != nil {
			return err
		}
		if p, err = tx.Project.UpdateOneID(projectID).SetName(name).Save(ctx); err != nil {
			return err
		}
		return audit.RecordChange(ctx, tx, audit.ProjectUpdate, projectID, audit.Resource{Type: "project", ID: projectID, Name: name},
			audit.Diff("name", old.Name, name))
	})
	if err != nil {
		return Project{}, notFound(err)
	}
	return toProject(p, r), nil
}

// Delete removes a project; it fails with project_not_empty while servers, volumes, primary IPs, floating IPs, networks or snapshots exist.
func (s *Service) Delete(ctx context.Context, userID, projectID int64) error {
	if _, err := s.require(ctx, userID, projectID, RoleOwner); err != nil {
		return err
	}
	return s.deleteProject(ctx, projectID)
}

// deleteProject locks the project and deletes it unless HasServers reports servers, volumes or snapshots.
func (s *Service) deleteProject(ctx context.Context, projectID int64) error {
	return withTx(ctx, s.db, func(tx *ent.Client) error {
		if _, err := tx.Project.Query().Where(project.ID(projectID)).ForUpdate().Only(ctx); err != nil {
			return notFound(err)
		}
		busy, err := s.opts.HasServers(ctx, tx, projectID)
		if err != nil {
			return err
		}
		if busy {
			return apierr.New(http.StatusConflict, "project_not_empty", "Delete the project's servers, volumes, primary IPs, floating IPs, networks and snapshots first.")
		}
		if err := audit.RecordChange(ctx, tx, audit.ProjectDelete, projectID, audit.Resource{Type: "project", ID: projectID}); err != nil {
			return err
		}
		return tx.Project.DeleteOneID(projectID).Exec(ctx)
	})
}

func (s *Service) Members(ctx context.Context, userID, projectID int64) ([]Member, error) {
	if _, err := s.Role(ctx, userID, projectID); err != nil {
		return nil, err
	}
	ms, err := s.db.ProjectMember.Query().Where(projectmember.ProjectID(projectID)).
		WithUser().Order(projectmember.ByUserID()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Member, len(ms))
	for i, m := range ms {
		out[i] = toMember(m)
	}
	return out, nil
}

func (s *Service) Member(ctx context.Context, userID, projectID, memberID int64) (Member, error) {
	if _, err := s.Role(ctx, userID, projectID); err != nil {
		return Member{}, err
	}
	return member(ctx, s.db, projectID, memberID, false)
}

func member(ctx context.Context, db *ent.Client, projectID, memberID int64, lock bool) (Member, error) {
	q := db.ProjectMember.Query().
		Where(projectmember.ProjectID(projectID), projectmember.UserID(memberID)).WithUser()
	if lock {
		q = q.ForUpdate()
	}
	m, err := q.Only(ctx)
	if err != nil {
		return Member{}, notFound(err)
	}
	return toMember(m), nil
}

// changeMember locks the project and applies fn to the target member, guarding owner rules.
func (s *Service) changeMember(ctx context.Context, userID, projectID, memberID int64, newRole string, allowSelf bool, fn func(tx *ent.Client, m Member) error) (Member, error) {
	allowed := managers
	if allowSelf && userID == memberID {
		allowed = roles
	}
	callerRole, err := s.require(ctx, userID, projectID, allowed...)
	if err != nil {
		return Member{}, err
	}
	var out Member
	var projectName, oldRole string
	err = withTx(ctx, s.db, func(tx *ent.Client) error {
		p, err := tx.Project.Query().Where(project.ID(projectID)).ForUpdate().Only(ctx)
		if err != nil {
			return notFound(err)
		}
		m, err := member(ctx, tx, projectID, memberID, true)
		if err != nil {
			return err
		}
		if (m.Role == RoleOwner || newRole == RoleOwner) && callerRole != RoleOwner {
			return errForbidden
		}
		if m.Role == RoleOwner && newRole != RoleOwner {
			n, err := tx.ProjectMember.Query().
				Where(projectmember.ProjectID(projectID), projectmember.Role(RoleOwner)).Count(ctx)
			if err != nil {
				return err
			}
			if n <= 1 {
				return errLastOwner
			}
		}
		before, err := accessGiven(ctx, tx, projectID, memberID)
		if err != nil {
			return err
		}
		if err := fn(tx, m); err != nil {
			return err
		}
		left, err := accessGiven(ctx, tx, projectID, memberID)
		if err != nil {
			return err
		}
		ev, role := audit.MemberUpdate, any(newRole)
		if newRole == "" {
			ev, role = audit.MemberRemove, nil
		}
		if err := audit.RecordChange(ctx, tx, ev, projectID, audit.Resource{Type: "user", ID: memberID, Name: m.Email},
			audit.Diff("role", m.Role, role), before.revoked(left)); err != nil {
			return err
		}
		projectName, oldRole = p.Name, m.Role
		m.Role = newRole
		out = m
		return nil
	})
	if err == nil && oldRole != newRole {
		msg := mail.AccessRemoved(projectName)
		if newRole != "" {
			link := fmt.Sprintf("%s/p/%d/servers", strings.TrimRight(s.opts.BaseURL, "/"), projectID)
			msg = mail.RoleChanged(link, projectName, newRole)
		}
		if err := s.opts.Mail.Send(ctx, out.Email, msg); err != nil {
			s.opts.Logger.Warn("project notification failed", "err", err, "project_id", projectID)
		}
	}
	return out, err
}

func (s *Service) SetRole(ctx context.Context, userID, projectID, memberID int64, role string) (Member, error) {
	if err := validRole(role); err != nil {
		return Member{}, err
	}
	return s.changeMember(ctx, userID, projectID, memberID, role, false, func(tx *ent.Client, m Member) error {
		_, err := tx.ProjectMember.Update().
			Where(projectmember.ProjectID(projectID), projectmember.UserID(memberID)).SetRole(role).Save(ctx)
		if err != nil {
			return err
		}
		if !slices.Contains(managers, role) {
			if err := deleteInvitesBy(ctx, tx, projectID, memberID); err != nil {
				return err
			}
			return deleteTokensBy(ctx, tx, projectID, memberID)
		}
		if m.Role == RoleOwner && role != RoleOwner {
			// Owner invites need an owner creator, so drop them on demotion.
			_, err = tx.Invite.Delete().Where(invite.ProjectID(projectID), invite.CreatedBy(memberID),
				invite.AcceptedAtIsNil(), invite.Role(RoleOwner)).Exec(ctx)
		}
		return err
	})
}

// RemoveMember removes memberID; any member may remove themselves, others need a manager.
func (s *Service) RemoveMember(ctx context.Context, userID, projectID, memberID int64) error {
	_, err := s.changeMember(ctx, userID, projectID, memberID, "", true, func(tx *ent.Client, _ Member) error {
		_, err := tx.ProjectMember.Delete().
			Where(projectmember.ProjectID(projectID), projectmember.UserID(memberID)).Exec(ctx)
		if err != nil {
			return err
		}
		if err := deleteInvitesBy(ctx, tx, projectID, memberID); err != nil {
			return err
		}
		return deleteTokensBy(ctx, tx, projectID, memberID)
	})
	return err
}

// access is what someone gave others in a project. It goes when they lose the right to manage it.
type access struct{ tokens, invites int }

func accessGiven(ctx context.Context, tx *ent.Client, projectID, userID int64) (a access, err error) {
	if a.tokens, err = tx.APIToken.Query().Where(apitoken.ProjectID(projectID), apitoken.CreatedBy(userID)).Count(ctx); err != nil {
		return a, err
	}
	a.invites, err = tx.Invite.Query().Where(invite.ProjectID(projectID), invite.CreatedBy(userID), invite.AcceptedAtIsNil(),
		invite.ExpiresAtGT(time.Now())).Count(ctx)
	return a, err
}

// revoked names what is gone now that only left remains.
func (a access) revoked(left access) []audit.Change {
	var out []audit.Change
	if n := a.tokens - left.tokens; n > 0 {
		out = append(out, audit.Diff("api_tokens_revoked", nil, n)...)
	}
	if n := a.invites - left.invites; n > 0 {
		out = append(out, audit.Diff("invites_revoked", nil, n)...)
	}
	return out
}

// deleteInvitesBy drops pending invites a user created once they can no longer manage the project.
func deleteInvitesBy(ctx context.Context, tx *ent.Client, projectID, creatorID int64) error {
	_, err := tx.Invite.Delete().
		Where(invite.ProjectID(projectID), invite.CreatedBy(creatorID), invite.AcceptedAtIsNil()).Exec(ctx)
	return err
}

// deleteTokensBy revokes the API tokens a user created once they can no longer manage the project.
func deleteTokensBy(ctx context.Context, tx *ent.Client, projectID, creatorID int64) error {
	_, err := tx.APIToken.Delete().Where(apitoken.ProjectID(projectID), apitoken.CreatedBy(creatorID)).Exec(ctx)
	return err
}

// PendingInvite is an unaccepted, unexpired invite.
type PendingInvite struct {
	ID        int64
	Email     string
	Role      string
	CreatedBy int64
	ExpiresAt time.Time
}

func (s *Service) Invites(ctx context.Context, userID, projectID int64) ([]PendingInvite, error) {
	if _, err := s.require(ctx, userID, projectID, managers...); err != nil {
		return nil, err
	}
	rows, err := s.db.Invite.Query().
		Where(invite.ProjectID(projectID), invite.AcceptedAtIsNil(), invite.ExpiresAtGT(time.Now())).
		Order(invite.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PendingInvite, len(rows))
	for i, r := range rows {
		out[i] = PendingInvite{ID: r.ID, Email: r.Email, Role: r.Role, CreatedBy: r.CreatedBy, ExpiresAt: r.ExpiresAt}
	}
	return out, nil
}

func (s *Service) RevokeInvite(ctx context.Context, userID, projectID, inviteID int64) error {
	if _, err := s.require(ctx, userID, projectID, managers...); err != nil {
		return err
	}
	return withTx(ctx, s.db, func(tx *ent.Client) error {
		inv, err := tx.Invite.Query().
			Where(invite.ID(inviteID), invite.ProjectID(projectID), invite.AcceptedAtIsNil()).ForUpdate().Only(ctx)
		if err != nil {
			return notFound(err)
		}
		if err := audit.RecordChange(ctx, tx, audit.InviteRevoke, projectID, audit.Resource{Type: "invite", ID: inv.ID, Name: inv.Email}); err != nil {
			return err
		}
		return tx.Invite.DeleteOne(inv).Exec(ctx)
	})
}

// Invite stores a single-use invite, emails it, and returns its URL.
func (s *Service) Invite(ctx context.Context, userID, projectID int64, email, role string) (string, error) {
	callerRole, err := s.require(ctx, userID, projectID, managers...)
	if err != nil {
		return "", err
	}
	if err := validRole(role); err != nil {
		return "", err
	}
	if role == RoleOwner && callerRole != RoleOwner {
		return "", errForbidden
	}
	email = auth.NormalizeEmail(email)
	if !mail.ValidAddress(email) {
		return "", apierr.New(http.StatusUnprocessableEntity, "invalid_input", "a valid email is required")
	}
	p, err := s.db.Project.Get(ctx, projectID)
	if err != nil {
		return "", notFound(err)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	tok := base64.RawURLEncoding.EncodeToString(raw)
	expires := time.Now().Add(InviteTTL)
	err = withTx(ctx, s.db, func(tx *ent.Client) error {
		inv, err := tx.Invite.Create().SetProjectID(projectID).SetCreatedBy(userID).SetEmail(email).SetRole(role).
			SetTokenHash(auth.HashSecret(tok)).SetExpiresAt(expires).Save(ctx)
		if err != nil {
			return err
		}
		return audit.RecordChange(ctx, tx, audit.InviteCreate, projectID, audit.Resource{Type: "invite", ID: inv.ID, Name: email},
			audit.Diff("role", nil, role))
	})
	if err != nil {
		return "", err
	}
	link := strings.TrimRight(s.opts.BaseURL, "/") + "/invite/" + tok
	msg := mail.Invitation(link, p.Name, role, expires.UTC().Format("2 Jan 2006, 15:04 MST"))
	if err := s.opts.Mail.Send(ctx, email, msg); err != nil {
		s.opts.Logger.Warn("send invite email", "err", err, "project_id", projectID)
	}
	return link, nil
}

// Accepted is the outcome of AcceptInvite; NewUser is set when an account was created.
type Accepted struct {
	Project Project
	NewUser *auth.User
}

var errInviteMismatch = apierr.New(http.StatusForbidden, "invite_email_mismatch", "this invite was sent to a different email address")

var errLoginRequired = apierr.New(http.StatusUnauthorized, "login_required", "log in to accept this invite")

// AcceptInvite adds u, or a new account if selfSignup or an admin made the invite, to the invite's project.
func (s *Service) AcceptInvite(ctx context.Context, token string, u *auth.User, name, password string, selfSignup bool) (Accepted, error) {
	return s.AcceptVerifiedInvite(ctx, token, u, name, password, "", selfSignup)
}

func (s *Service) AcceptVerifiedInvite(ctx context.Context, token string, u *auth.User, name, password, proof string, selfSignup bool) (Accepted, error) {
	hash := auth.HashSecret(token)
	inv, err := s.liveInvite(ctx, s.db, hash, false)
	if err != nil {
		return Accepted{}, err
	}
	if u != nil && auth.NormalizeEmail(u.Email) != inv.Email {
		return Accepted{}, errInviteMismatch
	}
	if u == nil && !selfSignup {
		admin, err := s.db.User.Query().Where(user.ID(inv.CreatedBy), user.IsAdmin(true)).Exist(ctx)
		if err != nil {
			return Accepted{}, err
		}
		if !admin {
			return Accepted{}, errLoginRequired
		}
	}
	var out Accepted
	err = withTx(ctx, s.db, func(tx *ent.Client) error {
		var uid int64
		if u != nil {
			uid = u.ID
		} else {
			taken, err := tx.User.Query().Where(user.Email(inv.Email)).Exist(ctx)
			if err != nil {
				return err
			}
			if taken {
				return apierr.New(http.StatusConflict, "email_taken", "an account with this email exists; log in to accept the invite")
			}
			u, err := s.opts.Auth.RegisterTx(ctx, tx, inv.Email, password, name, token, proof)
			if err != nil {
				return err
			}
			uid, out.NewUser = u.ID, &u
		}
		inv, err := s.liveInvite(ctx, tx, hash, true)
		if err != nil {
			return err
		}
		if err := usableInvite(ctx, tx, inv); err != nil {
			return err
		}
		if _, err := roleIn(ctx, tx, uid, inv.ProjectID); err == nil {
			return apierr.New(http.StatusConflict, "already_member", "you are already a member of this project")
		}
		if err := tx.ProjectMember.Create().SetProjectID(inv.ProjectID).SetUserID(uid).SetRole(inv.Role).Exec(ctx); err != nil {
			return err
		}
		if err := tx.Invite.UpdateOneID(inv.ID).SetAcceptedAt(time.Now()).Exec(ctx); err != nil {
			return err
		}
		p, err := tx.Project.Get(ctx, inv.ProjectID)
		if err != nil {
			return err
		}
		out.Project = toProject(p, inv.Role)
		who := audit.As(ctx, audit.KindUser, uid, inv.Email)
		return audit.Record(ctx, tx, audit.Entry{Event: audit.InviteAccept, ProjectID: p.ID, Actor: &who,
			Resources: []audit.Resource{{Type: "user", ID: uid, Name: inv.Email}}, Changes: audit.Diff("role", nil, inv.Role)})
	})
	if err != nil {
		return Accepted{}, err
	}
	if out.NewUser != nil {
		if err := s.opts.Auth.Registered(ctx, out.NewUser.ID); err != nil {
			return Accepted{}, err
		}
		s.opts.Auth.Welcome(ctx, out.NewUser.Email)
	}
	return out, nil
}

// usableInvite checks the creator still manages the project (and owns it, for owner invites).
func usableInvite(ctx context.Context, db *ent.Client, inv *ent.Invite) error {
	r, err := roleIn(ctx, db, inv.CreatedBy, inv.ProjectID)
	if err != nil || !slices.Contains(managers, r) || (inv.Role == RoleOwner && r != RoleOwner) {
		return errNotFound
	}
	return nil
}

// InvitePreview describes a live invite to someone holding its token.
type InvitePreview struct {
	ProjectName, Email, Role, InviterName string
	ExpiresAt                             time.Time
	AccountExists, CanCreateAccount       bool
	// EmailDomainBlocked means Email has no account and isn't in an allowed domain.
	EmailDomainBlocked bool
}

// PreviewInvite applies AcceptInvite's validity rule without accepting.
func (s *Service) PreviewInvite(ctx context.Context, token string, selfSignup bool) (InvitePreview, error) {
	inv, err := s.liveInvite(ctx, s.db, auth.HashSecret(token), false)
	if err != nil {
		return InvitePreview{}, err
	}
	if err := usableInvite(ctx, s.db, inv); err != nil {
		return InvitePreview{}, err
	}
	p, err := s.db.Project.Get(ctx, inv.ProjectID)
	if err != nil {
		return InvitePreview{}, notFound(err)
	}
	creator, err := s.db.User.Get(ctx, inv.CreatedBy)
	if err != nil {
		return InvitePreview{}, notFound(err)
	}
	exists, err := s.db.User.Query().Where(user.Email(inv.Email)).Exist(ctx)
	if err != nil {
		return InvitePreview{}, err
	}
	blocked := false
	if !exists {
		if err := auth.CheckEmailDomain(ctx, s.db, inv.Email); errors.Is(err, auth.ErrEmailDomain) {
			blocked = true
		} else if err != nil {
			return InvitePreview{}, err
		}
	}
	name := creator.Name
	if strings.TrimSpace(name) == "" {
		name = creator.Email
	}
	return InvitePreview{
		ProjectName: p.Name, Email: inv.Email, Role: inv.Role, InviterName: name, ExpiresAt: inv.ExpiresAt,
		AccountExists: exists, CanCreateAccount: !blocked && (selfSignup || creator.IsAdmin), EmailDomainBlocked: blocked,
	}, nil
}

func (s *Service) liveInvite(ctx context.Context, db *ent.Client, hash []byte, lock bool) (*ent.Invite, error) {
	q := db.Invite.Query().Where(invite.TokenHash(hash), invite.AcceptedAtIsNil(), invite.ExpiresAtGT(time.Now()))
	if lock {
		q = q.ForUpdate()
	}
	inv, err := q.Only(ctx)
	return inv, notFound(err)
}

func (s *Service) Tokens(ctx context.Context, userID, projectID int64) ([]Token, error) {
	if _, err := s.require(ctx, userID, projectID, managers...); err != nil {
		return nil, err
	}
	rows, err := s.db.APIToken.Query().Where(apitoken.ProjectID(projectID)).Order(apitoken.ByID()).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Token, len(rows))
	for i, r := range rows {
		out[i] = toToken(r)
	}
	return out, nil
}

func toToken(r *ent.APIToken) Token {
	return Token{ID: r.ID, Name: r.Name, Permission: r.Permission, CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt, CreatedBy: r.CreatedBy}
}

// CreateToken returns the token row and its plaintext, which is never stored.
func (s *Service) CreateToken(ctx context.Context, userID, projectID int64, name, perm string) (Token, string, error) {
	if _, err := s.require(ctx, userID, projectID, managers...); err != nil {
		return Token{}, "", err
	}
	name, err := validName(name)
	if err != nil {
		return Token{}, "", err
	}
	if perm != auth.PermRead && perm != auth.PermReadWrite {
		return Token{}, "", apierr.New(http.StatusUnprocessableEntity, "invalid_input", "permission must be read or read_write")
	}
	plain, hash, err := auth.NewAPIToken()
	if err != nil {
		return Token{}, "", err
	}
	var row *ent.APIToken
	err = withTx(ctx, s.db, func(tx *ent.Client) error {
		var err error
		if row, err = tx.APIToken.Create().SetProjectID(projectID).SetCreatedBy(userID).SetName(name).SetPermission(perm).SetTokenHash(hash).Save(ctx); err != nil {
			return err
		}
		return audit.RecordChange(ctx, tx, audit.APITokenCreate, projectID, audit.Resource{Type: "api_token", ID: row.ID, Name: name},
			audit.Diff("permission", nil, perm))
	})
	if err != nil {
		return Token{}, "", err
	}
	return toToken(row), plain, nil
}

func (s *Service) RevokeToken(ctx context.Context, userID, projectID, tokenID int64) error {
	if _, err := s.require(ctx, userID, projectID, managers...); err != nil {
		return err
	}
	return withTx(ctx, s.db, func(tx *ent.Client) error {
		row, err := tx.APIToken.Query().Where(apitoken.ID(tokenID), apitoken.ProjectID(projectID)).ForUpdate().Only(ctx)
		if err != nil {
			return notFound(err)
		}
		if err := audit.RecordChange(ctx, tx, audit.APITokenDelete, projectID, audit.Resource{Type: "api_token", ID: tokenID, Name: row.Name}); err != nil {
			return err
		}
		return tx.APIToken.DeleteOne(row).Exec(ctx)
	})
}

func notFound(err error) error {
	if ent.IsNotFound(err) {
		return errNotFound
	}
	var e apierr.E
	if errors.As(err, &e) {
		return e
	}
	return err
}
