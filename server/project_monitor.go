package server

import "github.com/adrianliechti/wingman-agent/pkg/changes"

func (s *Project) hasClients() bool {
	return s != nil && s.host != nil && s.host.connected()
}

func (s *Project) flushFiles() {
	if s.fileMonitor != nil {
		s.fileMonitor.Flush()
	}
	s.workspaceChanged(Frame{Type: EvtFilesChanged})
}

func (s *Project) checkWorkspace() {
	ws := s.workspace

	gitNow := ws.IsGitRepo()
	if gitNow != s.prevGit {
		ws.SyncProjectMode()
		s.workspaceChanged(Frame{Type: EvtWorkspaceChanged})
		s.prevGit = gitNow
	}

	if !ws.HasChanges() {
		s.workspaceChanged(Frame{Type: EvtFilesChanged})
		return
	}
	fp := ws.ChangesFingerprint(s.ctx)
	if fp != s.prevFingerprint {
		s.prevFingerprint = fp
		s.workspaceChanged(Frame{Type: EvtFilesChanged})
	}
}

// checkGit notices commits, checkouts, staging and fetches by other programs.
// They need not change a file, and reading the metadata is cheap enough to do
// it more often than a workspace check.
func (s *Project) checkGit() {
	stamp := changes.Stamp(s.workspace.System(), s.workspace.RootPath)
	if stamp == s.gitStamp {
		return
	}
	s.gitStamp = stamp
	s.workspaceChanged(Frame{Type: EvtDiffsChanged})
	s.fileMonitor.Notify()
}

func (s *Project) refreshSkills() {
	if s.workspace.RefreshSkills() {
		s.workspaceChanged(Frame{Type: EvtSkillsChanged})
	}
}
