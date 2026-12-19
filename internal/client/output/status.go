package output

import clientDomain "github.com/nipalab/nipa/internal/client/domain"

type Status struct {
	Branch string      `json:"branch,omitempty"`
	Head   *StatusHead `json:"head,omitempty"`
	// Root is the project folder a re-rooted working copy (nipa clone
	// --root) shows as its root; the paths are relative to it.
	Root      string   `json:"root,omitempty"`
	Staged    []string `json:"staged"`
	Deleted   []string `json:"deleted"`
	Modified  []string `json:"modified"`
	Untracked []string `json:"untracked"`
	Missing   []string `json:"missing"`
	Conflicts []string `json:"conflicts"`
	// Warnings are the status warnings the CLI prints to stderr, such as a
	// malformed .nipaexternals that disables every declared boundary.
	Warnings []string `json:"warnings,omitempty"`
	// Externals lists the externals that are not ok (docs/EXTERNALS.md
	// 4.5), all of them with --externals; omitted when there are none.
	Externals []External `json:"externals,omitempty"`

	Maintenance *clientDomain.MaintenanceStatus `json:"maintenance,omitempty"`
}

type StatusHead struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

func NewStatus(st *clientDomain.Status) Status {
	out := Status{
		Branch:    st.Branch,
		Root:      st.Root,
		Staged:    paths(st.Staged),
		Deleted:   paths(st.Deleted),
		Modified:  paths(st.Modified),
		Untracked: paths(st.Untracked),
		Missing:   paths(st.Missing),
		Conflicts: paths(st.Conflicts),
		Warnings:  st.Warnings,
	}
	if st.Head != nil {
		out.Head = &StatusHead{Kind: st.Head.Kind, Name: st.Head.Name}
	}
	return out
}

func paths(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
