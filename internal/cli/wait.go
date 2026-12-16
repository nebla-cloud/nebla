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

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/nebla-cloud/nebla/internal/cli/apiclient"
	"github.com/nebla-cloud/nebla/sdk/nebla"
	"github.com/spf13/cobra"
)

var (
	pollBase = time.Second
	pollMax  = 5 * time.Second
)

// ErrInterrupted means waiting stopped while the action kept running.
var ErrInterrupted = errors.New("interrupted")

type interruptedError struct{ id int64 }

func (e interruptedError) Error() string {
	return fmt.Sprintf("stopped waiting; action %d keeps running", e.id)
}

func (e interruptedError) Is(target error) bool { return target == ErrInterrupted }

type waitOpts struct {
	NoWait  bool
	Timeout time.Duration
}

func addWaitFlags(cmd *cobra.Command) *waitOpts {
	o := &waitOpts{}
	cmd.Flags().BoolVar(&o.NoWait, "no-wait", false, "print the action id and return without waiting")
	cmd.Flags().DurationVar(&o.Timeout, "timeout", 0, "stop waiting after this long (0 waits forever)")
	return o
}

// Wait polls each action in order until it finishes, writing progress to w.
func (a *API) Wait(ctx context.Context, w io.Writer, tty bool, ids ...int64) ([]nebla.Action, error) {
	parent := ctx
	if a.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, a.Timeout)
		defer cancel()
	}
	done := make([]nebla.Action, 0, len(ids))
	for _, id := range ids {
		act, err := a.waitOne(ctx, w, tty, id)
		if err != nil {
			if ctx.Err() != nil {
				if tty {
					fmt.Fprintln(w)
				}
				if parent.Err() == nil {
					return done, fmt.Errorf("timed out after %s waiting for action %d; it keeps running", a.Timeout, id)
				}
				return done, interruptedError{id}
			}
			if tty && act.Status != nebla.ActionStatusError {
				fmt.Fprintln(w)
			}
			return done, err
		}
		done = append(done, act)
	}
	return done, nil
}

func (a *API) waitOne(ctx context.Context, w io.Writer, tty bool, id int64) (nebla.Action, error) {
	delay := pollBase
	for n := 0; ; n++ {
		v, err := a.C.Actions.Get(ctx, id)
		if err != nil {
			return nebla.Action{}, err
		}
		act := *v
		label := fmt.Sprintf("%s (%d)", act.Command, act.ID)
		if tty {
			fmt.Fprintf(w, "\rWaiting for %s ... %d%%", label, act.Progress)
		} else if n == 0 {
			fmt.Fprintf(w, "Waiting for %s\n", label)
		}
		switch act.Status {
		case nebla.ActionStatusSuccess:
			if tty {
				fmt.Fprintf(w, "\rWaiting for %s ... done\n", label)
			} else {
				fmt.Fprintf(w, "%s: success\n", label)
			}
			return act, nil
		case nebla.ActionStatusError:
			if tty {
				fmt.Fprintf(w, "\rWaiting for %s ... error\n", label)
			} else {
				fmt.Fprintf(w, "%s: error\n", label)
			}
			var msg, code string
			if act.Error != nil {
				msg, code = act.Error.Message, act.Error.Code
			}
			if msg == "" {
				msg = "unknown error"
			}
			if code != "" {
				msg = fmt.Sprintf("%s (%s)", msg, code)
			}
			return act, fmt.Errorf("action %s failed: %s", label, msg)
		}
		t := time.NewTimer(delay)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return act, ctx.Err()
		}
		delay = min(delay*3/2, pollMax)
	}
}

// waitAction waits for act unless --no-wait and returns its final state.
func (a *app) waitAction(cmd *cobra.Command, api *API, wo *waitOpts, act nebla.Action) (nebla.Action, error) {
	if wo.NoWait {
		return act, nil
	}
	api.Timeout = wo.Timeout
	done, err := api.Wait(cmd.Context(), a.env.Stderr, a.stderrTTY(), act.ID)
	if err != nil {
		return act, err
	}
	return done[0], nil
}

// waitActionOld is waitAction for write paths still on the old client. It
// converts through JSON because both action shapes are identical.
// Removed once every write path is ported.
func (a *app) waitActionOld(cmd *cobra.Command, api *API, wo *waitOpts, act apiclient.Action) (apiclient.Action, error) {
	var in nebla.Action
	if err := convertJSON(act, &in); err != nil {
		return act, err
	}
	out, err := a.waitAction(cmd, api, wo, in)
	var res apiclient.Action
	if cerr := convertJSON(out, &res); cerr != nil {
		return act, cerr
	}
	return res, err
}

func convertJSON(from, to any) error {
	b, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, to)
}

// oldAction converts an SDK action to the old client's shape for write paths
// not yet ported. Removed with waitActionOld.
func oldAction(act nebla.Action) apiclient.Action {
	var out apiclient.Action
	_ = convertJSON(act, &out)
	return out
}

// sdkValue converts a value from the old client to its SDK type. The shapes are
// identical, so it cannot fail for the types used. Removed with waitActionOld.
func sdkValue[T any](old any) T {
	var out T
	_ = convertJSON(old, &out)
	return out
}
