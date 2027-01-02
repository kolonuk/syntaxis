// SPDX-License-Identifier: GPL-2.0-or-later

// Package lifecycle enforces data-retention policy: stale sandbox containers
// are handled by the sandbox reaper; this package handles workspaces. A
// workspace goes with its last session, or after RetentionDays without use, with a warning email
// first and a per-user "keep" flag.
package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/kolonuk/syntaxis/internal/mail"
	"github.com/kolonuk/syntaxis/internal/sandbox"
	"github.com/kolonuk/syntaxis/internal/store"
)

// Policy configures workspace retention.
type Policy struct {
	RetentionDays int // 0 = keep forever
	WarnDays      int // warn this many days before deletion (default 3)
}

// Job runs retention.
type Job struct {
	Store   store.Store
	Runtime sandbox.Runtime
	Mail    mail.Mailer
	Policy  Policy
	BaseURL string
	Now     func() time.Time
}

// Result summarises a pass.
type Result struct {
	Warned, Deleted []int64
}

func keepKey(uid int64) string   { return "ws_keep:" + strconv.FormatInt(uid, 10) }
func warnedKey(uid int64) string { return "ws_warned:" + strconv.FormatInt(uid, 10) }

// Keep marks a workspace as kept (user pressed "keep"); it also resets the clock.
func (j *Job) Keep(ctx context.Context, uid int64, keep bool) error {
	v := "false"
	if keep {
		v = "true"
	}
	_ = j.Store.SetSetting(ctx, warnedKey(uid), "")
	return j.Store.SetSetting(ctx, keepKey(uid), v)
}

// legacyKey is set for users who have the one shared volume that sessions used before each had its own.
func legacyKey(uid int64) string { return "ws_legacy:" + strconv.FormatInt(uid, 10) }

// due is a workspace that is about to be deleted.
type due struct {
	name, key string
	left      int // days
}

// Run performs one pass over all users: it removes the volumes of deleted sessions, deletes workspaces
// nobody has used for the retention period, and warns their owners a few days before.
func (j *Job) Run(ctx context.Context) (Result, error) {
	var res Result
	_ = RemoveOrphans(ctx, j.Store, j.Runtime, 0) // what cannot be removed yet is tried again next time
	if j.Policy.RetentionDays <= 0 {
		return res, nil
	}
	now := time.Now()
	if j.Now != nil {
		now = j.Now()
	}
	warn := j.Policy.WarnDays
	if warn <= 0 {
		warn = 3
	}
	day := 24 * time.Hour
	retention := time.Duration(j.Policy.RetentionDays) * day
	users, err := j.Store.ListUsers(ctx)
	if err != nil {
		return res, err
	}
	for _, u := range users {
		if keep, _ := j.Store.GetSetting(ctx, keepKey(u.ID), "false"); keep == "true" {
			continue
		}
		all, err := j.Store.ListWorkspaces(ctx, u.ID)
		if err != nil {
			continue
		}
		legacy, _ := j.Store.GetSetting(ctx, legacyKey(u.ID), "")
		var soon []due
		for _, w := range all {
			if w.Name == "" && legacy == "" {
				continue
			}
			volume, key := sandbox.SessionVolume(u.ID, w.Name), warnedKey(u.ID)
			if w.Name != "" {
				key += ":" + w.Name
			}
			idle := now.Sub(w.LastUsed)
			if idle < retention-time.Duration(warn)*day {
				continue
			}
			if _, err := j.Runtime.VolumeUsage(ctx, volume); errors.Is(err, sandbox.ErrNotFound) {
				continue // nothing was ever kept there, or it is gone already
			}
			if idle < retention {
				if at, _ := j.Store.GetSetting(ctx, key, ""); at == "" {
					soon = append(soon, due{w.Name, key, int((retention - idle + day - 1) / day)})
				}
				continue
			}
			if running, _ := j.hasLiveSandbox(ctx, u.ID, volume); running {
				continue // never delete under a running sandbox
			}
			if err := j.Runtime.RemoveVolume(ctx, volume); err != nil {
				continue
			}
			_ = j.Store.WorkspaceRemoved(ctx, u.ID, w.Name)
			if w.Name == "" {
				_ = j.Store.DeleteSetting(ctx, legacyKey(u.ID))
			}
			_ = j.Store.SetSetting(ctx, key, "")
			_, _ = j.Store.AppendAudit(ctx, "system", "workspace.delete", fmt.Sprintf("user:%d", u.ID), fmt.Sprintf("%s unused for %d days", volume, int(idle/day)))
			res.Deleted = append(res.Deleted, u.ID)
		}
		if len(soon) > 0 && j.warnUser(ctx, u, soon) {
			for _, d := range soon {
				_ = j.Store.SetSetting(ctx, d.key, strconv.FormatInt(now.Unix(), 10))
			}
			res.Warned = append(res.Warned, u.ID)
		}
	}
	return res, nil
}

// warnUser sends one email about all the workspaces of a user that will be deleted soon.
func (j *Job) warnUser(ctx context.Context, u store.User, soon []due) bool {
	titles := map[string][]string{}
	ss, _ := j.Store.ListChatSessions(ctx, u.ID)
	for _, s := range ss {
		titles[s.Workspace] = append(titles[s.Workspace], s.Title)
	}
	var b strings.Builder
	for i, d := range soon {
		if i == 20 {
			fmt.Fprintf(&b, "- and %d more\n", len(soon)-i)
			break
		}
		name := strings.Join(titles[d.name], ", ")
		if d.name == "" {
			name = "the files your older sessions share"
		}
		fmt.Fprintf(&b, "- %s: in about %d day(s)\n", name, d.left)
	}
	body := fmt.Sprintf("Hello %s,\n\nThe files of these Syntaxis sessions have not been used for a while and will be deleted:\n\n%s\nSend a message in a session, or press Keep, to stop this. Export anything you need first. The conversations are kept.\n\n%s\n", u.Name, b.String(), j.BaseURL)
	return j.Mail.Send(ctx, mail.Message{To: u.Email, Subject: "Your Syntaxis workspace will be deleted soon", Body: body}) == nil
}

// RemoveOrphans removes the workspace volumes whose sessions have all been deleted: one user's, or
// everyone's when userID is 0. It returns the last error; a volume that is still in use is tried again
// on the next pass.
func RemoveOrphans(ctx context.Context, st store.Store, rt sandbox.Runtime, userID int64) error {
	ws, err := st.OrphanWorkspaces(ctx)
	if err != nil {
		return err
	}
	var last error
	for _, w := range ws {
		if userID != 0 && w.UserID != userID {
			continue
		}
		if err := rt.RemoveVolume(ctx, sandbox.SessionVolume(w.UserID, w.Name)); err != nil && !errors.Is(err, sandbox.ErrNotFound) {
			last = err
			continue
		}
		if err := st.WorkspaceRemoved(ctx, w.UserID, w.Name); err != nil {
			last = err
		}
	}
	return last
}

// hasLiveSandbox says whether a sandbox that mounts the volume is running or paused.
func (j *Job) hasLiveSandbox(ctx context.Context, uid int64, volume string) (bool, error) {
	cs, err := j.Runtime.List(ctx)
	if err != nil {
		return true, err // fail safe: assume live
	}
	for _, c := range cs {
		mounts := c.Labels[sandbox.LabelWorkspace]
		if mounts == "" {
			mounts = sandbox.WorkspaceVolume(uid) // made before the label existed
		}
		if c.Labels[sandbox.LabelUser] == strconv.FormatInt(uid, 10) && mounts == volume && (c.Running || c.Paused) {
			return true, nil
		}
	}
	return false, nil
}
