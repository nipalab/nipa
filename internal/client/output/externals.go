package output

import clientDomain "github.com/nipalab/nipa/internal/client/domain"

// External is one external in `nipa externals list --json` and the
// `externals` array of `nipa status --json`.
type External struct {
	Path       string   `json:"path"`
	URL        string   `json:"url"`
	Resolved   string   `json:"resolved,omitempty"`
	Pin        string   `json:"pin,omitempty"`
	Commit     string   `json:"commit,omitempty"`
	Tag        string   `json:"tag,omitempty"`
	Branch     string   `json:"branch,omitempty"`
	Float      bool     `json:"float,omitempty"`
	Root       string   `json:"root,omitempty"`
	Sparse     []string `json:"sparse,omitempty"`
	Optional   bool     `json:"optional,omitempty"`
	CheckedOut string   `json:"checked_out,omitempty"`
	Head       string   `json:"head,omitempty"`
	State      string   `json:"state"`
	Detail     string   `json:"detail,omitempty"`
	// Status is the external's own file status (with --status /
	// --externals). Its own type, so Status (which lists externals) has no
	// cycle for schema generators.
	Status *ExternalStatus `json:"status,omitempty"`
}

// ExternalStatus is the file status inside one external.
type ExternalStatus struct {
	Staged    []string `json:"staged"`
	Deleted   []string `json:"deleted"`
	Modified  []string `json:"modified"`
	Untracked []string `json:"untracked"`
	Missing   []string `json:"missing"`
	Conflicts []string `json:"conflicts"`
}

// ExternalsList is `nipa externals list --json`.
type ExternalsList struct {
	Externals []External `json:"externals"`
	Warnings  []string   `json:"warnings,omitempty"`
}

// NewExternals converts the usecase's external infos; never nil.
func NewExternals(infos []clientDomain.ExternalInfo) []External {
	out := make([]External, 0, len(infos))
	for _, i := range infos {
		e := External{
			Path: i.Path, URL: i.URL, Resolved: i.Resolved, Pin: i.Pin(), Commit: i.Commit, Tag: i.Tag,
			Branch: i.Branch, Float: i.Float, Root: i.Root, Sparse: i.Sparse, Optional: i.Optional,
			CheckedOut: i.CheckedOut, Head: i.Head, State: i.State, Detail: i.Detail,
		}
		if i.Status != nil {
			e.Status = &ExternalStatus{
				Staged: paths(i.Status.Staged), Deleted: paths(i.Status.Deleted), Modified: paths(i.Status.Modified),
				Untracked: paths(i.Status.Untracked), Missing: paths(i.Status.Missing), Conflicts: paths(i.Status.Conflicts),
			}
		}
		out = append(out, e)
	}
	return out
}
