// SPDX-License-Identifier: GPL-2.0-or-later

package server

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/kolonuk/syntaxis/internal/agent"
	"github.com/kolonuk/syntaxis/internal/lifecycle"
	"github.com/kolonuk/syntaxis/internal/sandbox"
	"github.com/kolonuk/syntaxis/internal/store"
)

// handleResources reports live CPU and memory use for the caller's session.
func (a *App) handleResources(w http.ResponseWriter, r *http.Request) {
	s, ok := a.ownSession(w, r)
	if !ok {
		return
	}
	out := map[string]any{"active": false}
	if a.Monitor != nil {
		if res, ok := a.Monitor.Snapshot(s.ID); ok {
			out = map[string]any{
				"active": true, "cpu_percent": res.CPUPercent, "cpu_typical": res.CPUMedian, "cpu_busiest": res.CPUP90,
				"cpu_cores": res.CPUCap, "cpu_cores_normal": res.CPUCapNormal,
				"memory_bytes": res.MemoryBytes, "memory_limit": res.MemoryLimit,
				"throttled": res.Throttled, "paused": res.Paused, "cpu_seconds": res.CPUSeconds,
				"disk_bytes": res.DiskBytes, "disk_limit": res.DiskLimit,
			}
		}
	}
	out["hook_seconds"] = a.hookSeconds(s.ID)
	writeJSON(w, http.StatusOK, out)
}

// addHookTime and hookSeconds keep how long a session's hooks have run, for the Resources tab.
func (a *App) addHookTime(session string, d time.Duration) {
	a.hookMu.Lock()
	defer a.hookMu.Unlock()
	if a.hookTimes == nil {
		a.hookTimes = map[string]time.Duration{}
	}
	a.hookTimes[session] += d
}

func (a *App) hookSeconds(session string) float64 {
	a.hookMu.Lock()
	defer a.hookMu.Unlock()
	return a.hookTimes[session].Seconds()
}

// SandboxEvent tells the user (and the audit log) what the monitor did to their sandbox.
func (a *App) SandboxEvent(session string, ev sandbox.Event) {
	msg := ""
	switch ev.Action {
	case sandbox.ActionWarn:
		msg = "Heads up: " + ev.Reason + "."
	case sandbox.ActionThrottle:
		msg = "Your sandbox is being slowed down because it has been busy for a while (" + ev.Reason + ")."
	case sandbox.ActionPause:
		msg = "Your sandbox was paused: " + ev.Reason + ". Send a message to resume once the load is gone."
	case sandbox.ActionKill:
		msg = "Your sandbox was stopped: " + ev.Reason + "."
	case sandbox.ActionNone:
		msg = ev.Reason + "."
	}
	if msg == "" {
		return
	}
	if run := a.Runs.Get(session); run != nil && run.IsRunning() {
		run.Emit(agent.Event{Kind: agent.EvNotice, Data: map[string]any{"message": msg}})
	}
	if ev.Action != sandbox.ActionNone {
		_, _ = a.Store.AppendAudit(context.Background(), fmt.Sprintf("user:%d", ev.User), "sandbox."+ev.Action.String(), "session:"+session, ev.Reason)
	}
}

// userWorkspaces is how much all of a user's workspaces may hold together, as a multiple of the limit
// for one.
const userWorkspaces = 4

// workspaceFull says why a session may not go on because of the space its files take ("" when it may).
// A run would only make it worse; the terminal stays open so the user can delete files. The size is
// measured again first, so deleting files takes effect at once.
func (a *App) workspaceFull(ctx context.Context, s *store.ChatSession) string {
	if a.Monitor == nil {
		return ""
	}
	volume := sandbox.SessionVolume(s.UserID, s.Workspace)
	used, limit := a.Monitor.WorkspaceDisk(volume)
	if limit <= 0 {
		return ""
	}
	total, _ := a.Store.WorkspaceBytes(ctx, s.UserID)
	if used < limit && total < userWorkspaces*limit {
		return ""
	}
	a.Monitor.Remeasure(ctx, s.ID)
	if used, _ = a.Monitor.WorkspaceDisk(volume); used >= limit {
		return fmt.Sprintf("This session's workspace is full (%d MiB of %d MiB). Delete some files, for example in the terminal tab, then send your message again.", mib(used), mib(limit))
	}
	if total, _ = a.Store.WorkspaceBytes(ctx, s.UserID); total >= userWorkspaces*limit {
		return fmt.Sprintf("The files of all your sessions together take %d MiB of the %d MiB you may use. Delete sessions you no longer need, then send your message again.", mib(total), mib(userWorkspaces*limit))
	}
	return ""
}

func mib(n int64) int64 { return n >> 20 }

// removeSession deletes a session with its sandbox and, unless another session shares it, its
// workspace. A volume that cannot be removed now is left to the retention job.
func (a *App) removeSession(ctx context.Context, s *store.ChatSession) error {
	if run := a.Runs.Get(s.ID); run != nil {
		run.Stop()
	}
	a.Terms.CloseSession(s.ID, "The session was deleted.")
	if s.SandboxID != "" && a.Sandbox != nil {
		_ = a.Sandbox.Destroy(ctx, s.ID, s.SandboxID)
	}
	if err := a.Store.DeleteChatSession(ctx, s.ID); err != nil {
		return err
	}
	if a.Sandbox != nil {
		if err := lifecycle.RemoveOrphans(ctx, a.Store, a.Sandbox.RT, s.UserID); err != nil {
			a.Log.Info("a deleted session's workspace will be removed later", "session", s.ID, "err", err)
		}
	}
	return nil
}
