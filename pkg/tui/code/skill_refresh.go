package code

import "time"

// Refresh completions off the UI loop while typing. Explicit invocations
// also check for changes at submission time.
func (a *App) requestSkillRefresh() {
	if _, remote := a.remote(); remote || a.ctx == nil || a.ctx.Err() != nil || time.Since(a.skillRefreshAt) < time.Second || a.skillRefreshPending {
		return
	}
	a.skillRefreshPending = true
	a.skillRefreshAt = time.Now()
	workspace := a.agent.Workspace()
	go func() {
		changed := workspace.RefreshSkills()
		a.post(func() {
			a.skillRefreshPending = false
			if changed {
				a.metadataPending.Store(true)
				a.refreshMetadata()
				a.invalidate()
			}
		})
	}()
}
