package service

import (
	"github.com/nipalab/nipa/internal/client/ignore"
)

// GeneratedFolders groups new paths under the folders that look like build
// output or installed dependencies, largest first.
func (s *Service) GeneratedFolders(root string, paths []string) ([]ignore.Generated, error) {
	if err := s.knownRoot(root); err != nil {
		return nil, err
	}
	return ignore.DetectGenerated(root, paths), nil
}

// IgnoreFolders appends patterns to .nipaignore and returns how many were new.
func (s *Service) IgnoreFolders(root string, patterns []string) (int, error) {
	if err := s.knownRoot(root); err != nil {
		return 0, err
	}
	n, err := ignore.AppendRules(root, patterns)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		s.emit(EventRepoChanged, RepoChanged{Root: root})
	}
	return n, nil
}

// IgnoreTarget is a repo-relative path to add to an ignore file.
type IgnoreTarget struct {
	Path string `json:"path"`
	Dir  bool   `json:"dir"`
}

// IgnorePaths appends anchored rules for targets to the clone's shared
// .nipaignore, or to its local .nipa/ignore when local is true, and returns
// the rules used and how many were new.
func (s *Service) IgnorePaths(root string, targets []IgnoreTarget, local bool) (ignore.ApplyResult, error) {
	if err := s.knownRoot(root); err != nil {
		return ignore.ApplyResult{}, err
	}
	patterns := make([]string, 0, len(targets))
	for _, t := range targets {
		p, err := ignore.RuleFor(t.Path, t.Dir)
		if err != nil {
			return ignore.ApplyResult{}, err
		}
		patterns = append(patterns, p)
	}
	appendRules := ignore.AppendRules
	if local {
		appendRules = ignore.AppendLocalRules
	}
	n, err := appendRules(root, patterns)
	if err != nil {
		return ignore.ApplyResult{}, err
	}
	if n > 0 {
		s.emit(EventRepoChanged, RepoChanged{Root: root})
	}
	return ignore.ApplyResult{Added: n, Rules: patterns}, nil
}

// CanImportGitignore reports whether the clone has a root .gitignore but no
// .nipaignore yet.
func (s *Service) CanImportGitignore(root string) (bool, error) {
	if err := s.knownRoot(root); err != nil {
		return false, err
	}
	return ignore.CanImportGitignore(root), nil
}

// ImportGitignore copies the root .gitignore rules into .nipaignore.
func (s *Service) ImportGitignore(root string) (ignore.ImportResult, error) {
	if err := s.knownRoot(root); err != nil {
		return ignore.ImportResult{}, err
	}
	res, err := ignore.ImportGitignore(root)
	if err != nil {
		return ignore.ImportResult{}, err
	}
	s.emit(EventRepoChanged, RepoChanged{Root: root})
	return res, nil
}
