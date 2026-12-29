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
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/nebla-cloud/nebla/internal/actions"
	"github.com/nebla-cloud/nebla/internal/apierr"
	"github.com/nebla-cloud/nebla/internal/db"
	"github.com/nebla-cloud/nebla/internal/ent"
	"github.com/nebla-cloud/nebla/internal/pve"
)

const (
	KindResetPassword = "reset_password"
	resetTimeout      = 20 * time.Second
	settleTimeout     = 10 * time.Second
	// passwordAlphabet leaves out I, O, l, 0 and 1.
	passwordAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
	passwordGroups   = 4
	passwordGroupLen = 5
)

// vmStoppedDetail marks a reset that found the VM stopped; members get server_not_running.
const vmStoppedDetail = "vm is not running"

var errResetRate = apierr.New(http.StatusTooManyRequests, "rate_limited", "Too many password resets for this server. Try again later.")

// generatePassword returns four dash-joined groups of five characters from passwordAlphabet.
func generatePassword() (string, error) {
	limit := big.NewInt(int64(len(passwordAlphabet)))
	var b strings.Builder
	for g := range passwordGroups {
		if g > 0 {
			b.WriteByte('-')
		}
		for range passwordGroupLen {
			n, err := rand.Int(rand.Reader, limit)
			if err != nil {
				return "", err
			}
			b.WriteByte(passwordAlphabet[n.Int64()])
		}
	}
	return b.String(), nil
}

// ResetPassword sets a new root password through the guest agent and returns it once.
// After the action row exists, a failure returns the finished action with the error.
func (s *Service) ResetPassword(ctx context.Context, projectID, id int64) (actions.Action, string, error) {
	var act actions.Action
	var row *ent.Server
	err := db.WithTx(ctx, s.o.SQL, func(_ *sql.Tx, etx *ent.Client) error {
		var err error
		if row, err = LockServer(ctx, etx, projectID, id); err != nil {
			return err
		}
		switch {
		case row.Status != StatusRunning:
			return errNotRunning
		case row.Vmid == nil || row.Node == "":
			return errNotReady
		case !s.o.ResetLimiter.Allow(fmt.Sprintf("server:%d", id)):
			return errResetRate
		}
		act, err = actions.Create(ctx, etx, projectID, KindResetPassword, []actions.Resource{{ID: id, Type: ResourceType}})
		return err
	})
	if err != nil {
		return actions.Action{}, "", err
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), resetTimeout)
	defer cancel()
	pw, fail := s.resetRun(wctx, row)
	sctx, scancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
	defer scancel()
	if fail != nil {
		if err := actions.Fail(sctx, s.o.Ent, act.ID, fail.code, strings.TrimSpace(fail.detail)); err != nil {
			return actions.Action{}, "", err
		}
		done, err := actions.Get(sctx, s.o.Ent, projectID, act.ID)
		if err != nil {
			return actions.Action{}, "", err
		}
		if fail.detail == vmStoppedDetail {
			return done, "", errNotRunning
		}
		return done, "", resetError(fail.code)
	}
	return s.settleSuccess(sctx, projectID, act), pw, nil
}

// settleSuccess finishes the action; if that fails the password was still set, so it returns the action marked done locally.
func (s *Service) settleSuccess(ctx context.Context, projectID int64, act actions.Action) actions.Action {
	err := actions.Succeed(ctx, s.o.Ent, act.ID)
	if err == nil {
		var done actions.Action
		if done, err = actions.Get(ctx, s.o.Ent, projectID, act.ID); err == nil {
			if done.Status != "success" {
				s.o.Logger.Warn("reset_password: action already settled", "action_id", act.ID)
			}
			return done
		}
	}
	s.o.Logger.Error("reset_password: settle action", "action_id", act.ID, "err", err)
	now := time.Now()
	act.Status, act.Progress, act.Finished = "success", 100, &now
	return act
}

// resetError is the API error for an action failure code.
func resetError(code string) error {
	switch code {
	case actions.CodeAgentDisabled, actions.CodeAgentUnavailable, actions.CodeUnsupportedOS:
		return apierr.New(http.StatusConflict, code, actions.Message(KindResetPassword, code))
	case actions.CodeAgentForbidden:
		return apierr.New(http.StatusForbidden, code, actions.Message(KindResetPassword, code))
	case actions.CodeUnreachable:
		return apierr.New(http.StatusServiceUnavailable, "pve_unreachable", "This location can't be reached right now. Try again in a moment.")
	case actions.CodeTimedOut:
		return apierr.New(http.StatusGatewayTimeout, code, actions.Message(KindResetPassword, code))
	case actions.CodeServerMissing:
		return ErrMissing
	}
	return apierr.New(http.StatusBadGateway, actions.CodeFailed, actions.Message(KindResetPassword, actions.CodeFailed))
}

// resetRun does the Proxmox work and returns the new password or why it failed.
func (s *Service) resetRun(ctx context.Context, row *ent.Server) (string, *failure) {
	loc, err := s.o.Ent.Location.Get(ctx, row.LocationID)
	if err != nil {
		return "", &failure{actions.CodeFailed, "load location: " + err.Error()}
	}
	if !loc.PasswordResetOk {
		return "", &failure{actions.CodeAgentForbidden, "location does not allow guest password changes"}
	}
	pc, err := s.o.Catalog.ProxmoxFor(ctx, row.LocationID)
	if err != nil {
		return "", resetFailure(&stepError{"connect to proxmox", err})
	}
	vmid := *row.Vmid
	v, err := OwnedVM(ctx, pc, row.ID, vmid)
	if errors.Is(err, ErrMissing) {
		return "", &failure{actions.CodeServerMissing, fmt.Sprintf("vm %d is missing", vmid)}
	}
	if err != nil {
		return "", resetFailure(&stepError{"find vm", err})
	}
	cur, err := pc.CurrentConfig(ctx, v.Node, vmid)
	if err != nil {
		return "", resetFailure(&stepError{"read running config", err})
	}
	if strings.HasPrefix(cur["ostype"], "win") {
		return "", &failure{actions.CodeUnsupportedOS, "guest is windows"}
	}
	if !AgentEnabled(cur["agent"]) {
		cfg, err := pc.Config(ctx, v.Node, vmid)
		if err == nil && !AgentEnabled(cfg["agent"]) {
			err = pc.SetConfig(ctx, v.Node, vmid, map[string]string{"agent": enableAgent(cfg["agent"])})
		}
		if err != nil {
			return "", resetFailure(&stepError{"enable guest agent", err})
		}
		return "", &failure{actions.CodeAgentDisabled, "guest agent was off; enabled for the next power cycle"}
	}
	if err := pc.AgentPing(ctx, v.Node, vmid); err != nil {
		return "", pingFailure(err)
	}
	pw, err := generatePassword()
	if err != nil {
		return "", &failure{actions.CodeFailed, "generate password"}
	}
	if err := pc.SetUserPassword(ctx, v.Node, vmid, "root", pw); err != nil {
		return "", setPasswordFailure(err)
	}
	if err := dropStalePasswordMail(ctx, s.o.Ent, row.ID, 0); err != nil {
		s.o.Logger.Error("reset_password: drop unsent passwords", "server_id", row.ID, "err", err)
	}
	return pw, nil
}

// resetFailure is classify, with a Proxmox 502-504 answer counted as unreachable.
func resetFailure(err error) *failure {
	f := classify(err)
	var pe *pve.Error
	if errors.As(err, &pe) && pe.Status >= http.StatusBadGateway && pe.Status <= http.StatusGatewayTimeout {
		f.code = actions.CodeUnreachable
	}
	return &f
}

// pingFailure maps a failed ping; no answer, including a timeout, means the agent is unavailable.
func pingFailure(err error) *failure {
	var pe *pve.Error
	switch {
	case errors.Is(err, pve.ErrAgentNotConfigured):
		return &failure{actions.CodeAgentDisabled, err.Error()}
	case errors.Is(err, pve.ErrVMNotRunning):
		return &failure{actions.CodeFailed, vmStoppedDetail}
	case errors.Is(err, pve.ErrAgentNotRunning), errors.Is(err, context.DeadlineExceeded),
		errors.As(err, &pe) && strings.Contains(strings.ToLower(pe.Message), "timeout"):
		return &failure{actions.CodeAgentUnavailable, err.Error()}
	}
	return resetFailure(&stepError{"ping guest agent", err})
}

// setPasswordFailure maps a failed set-user-password; the detail is fixed text, never the error chain.
func setPasswordFailure(err error) *failure {
	var pe *pve.Error
	switch {
	case errors.As(err, &pe) && pe.Status == http.StatusForbidden:
		return &failure{actions.CodeAgentForbidden, "set user password: status 403"}
	case errors.Is(err, pve.ErrAgentNotConfigured):
		return &failure{actions.CodeAgentDisabled, "set user password: agent not configured"}
	case errors.Is(err, pve.ErrVMNotRunning):
		return &failure{actions.CodeFailed, vmStoppedDetail}
	case errors.Is(err, pve.ErrAgentNotRunning):
		return &failure{actions.CodeAgentUnavailable, "set user password: agent not running"}
	case errors.Is(err, context.DeadlineExceeded):
		return &failure{actions.CodeTimedOut, "set user password: timed out"}
	case errors.As(err, &pe):
		return &failure{actions.CodeFailed, fmt.Sprintf("set user password: status %d", pe.Status)}
	}
	return &failure{resetFailure(err).code, "set user password: request failed"}
}
