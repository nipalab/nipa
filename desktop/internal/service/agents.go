package service

import (
	"errors"
	"os"

	"github.com/nipalab/nipa/desktop/internal/clipath"
	"github.com/nipalab/nipa/internal/client/agentskill"
	agentplugin "github.com/nipalab/nipa/plugins/agent"
)

const (
	SkillMissing  = "missing"
	SkillCurrent  = "current"
	SkillOutdated = "outdated"
	SkillEdited   = "edited"
)

// SkillState describes the nipa skill for AI coding agents in a clone or in
// the home folder.
type SkillState struct {
	// Status is SkillMissing, SkillCurrent, SkillOutdated or SkillEdited.
	Status string `json:"status"`
	// Paths are the skill folders that hold a copy.
	Paths []string `json:"paths"`
	// Edited are the files an update would overwrite.
	Edited []string `json:"edited"`
	// AgentsFile is set when AGENTS.md has the Nipa section.
	AgentsFile bool `json:"agentsFile"`
}

// SkillStatus reports the skill of a clone.
func (s *Service) SkillStatus(root string) (SkillState, error) {
	if err := s.knownRoot(root); err != nil {
		return SkillState{}, err
	}
	return skillState(root)
}

// InstallSkill installs or updates the skill in a clone, and with agentsFile
// the Nipa section of its AGENTS.md. The files show up as changes to push.
// Edited files are only overwritten with force.
func (s *Service) InstallSkill(root string, agentsFile, force bool) (SkillState, error) {
	if err := s.knownRoot(root); err != nil {
		return SkillState{}, err
	}
	st, err := installSkill(root, agentsFile, force)
	if err != nil {
		return SkillState{}, err
	}
	s.emit(EventRepoChanged, RepoChanged{Root: root})
	return st, nil
}

// GlobalSkillStatus reports the skill in the home folder, which agents use in
// every project.
func (s *Service) GlobalSkillStatus() (SkillState, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return SkillState{}, err
	}
	return skillState(home)
}

// InstallGlobalSkill installs or updates the skill in the home folder.
func (s *Service) InstallGlobalSkill(force bool) (SkillState, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return SkillState{}, err
	}
	return installSkill(home, false, force)
}

func skillState(base string) (SkillState, error) {
	st, err := agentskill.Check(base, agentplugin.Skill())
	if err != nil {
		return SkillState{}, err
	}
	out := SkillState{Status: SkillCurrent, Paths: st.Dirs, Edited: st.Edited, AgentsFile: st.Block}
	switch {
	case len(st.Dirs) == 0:
		out.Status = SkillMissing
	case len(st.Edited) > 0:
		out.Status = SkillEdited
	case st.Outdated:
		out.Status = SkillOutdated
	}
	return out, nil
}

// installSkill updates the folders already in use, so a clone set up for one
// agent stays that way; a first install writes all of them. A section that is
// already in AGENTS.md is kept up to date too.
func installSkill(base string, agentsFile, force bool) (SkillState, error) {
	skill := agentplugin.Skill()
	st, err := agentskill.Check(base, skill)
	if err != nil {
		return SkillState{}, err
	}
	dirs := st.Dirs
	if len(dirs) == 0 {
		if dirs, err = agentskill.Dirs(nil); err != nil {
			return SkillState{}, err
		}
	}
	if len(st.Edited) > 0 && !force {
		return SkillState{}, errors.New("some skill files were edited; replace them or keep your version")
	}
	if _, err := agentskill.InstallAll(base, dirs, skill, agentsFile || st.Block, force); err != nil {
		return SkillState{}, err
	}
	return skillState(base)
}

// CommandLine reports whether terminals, and the agents that run in them, find
// the nipa command.
func (s *Service) CommandLine() (clipath.State, error) {
	exe, err := os.Executable()
	if err != nil {
		return clipath.State{}, err
	}
	return clipath.Check(exe), nil
}

// InstallCommandLine makes the nipa command shipped with the app available in
// terminals. macOS may ask for an administrator password; dismissing that
// dialog changes nothing and is not an error.
func (s *Service) InstallCommandLine() (clipath.State, error) {
	exe, err := os.Executable()
	if err != nil {
		return clipath.State{}, err
	}
	st, err := clipath.Install(exe)
	if errors.Is(err, clipath.ErrCancelled) {
		return clipath.Check(exe), nil
	}
	return st, err
}
