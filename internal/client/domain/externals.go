package domain

import "slices"

// ExternalsState is the parent-local record of what the last externals sync
// applied per mount path (meta key externals_state, docs/EXTERNALS.md 4.3).
// It is how a sync tells "the file changed this external" (apply it) from
// "the user moved the nested copy" (leave it), and finds the entries that
// left the file.
type ExternalsState struct {
	Entries map[string]ExternalState `json:"entries"`
}

// ExternalState is one applied entry: the declaration as the sync last
// applied it (resolved URL plus the options of the line) and the commit the
// nested copy was left at.
type ExternalState struct {
	// URL is the resolved clone URL (origin/org/project[/path]).
	URL      string   `json:"url"`
	Commit   string   `json:"commit,omitempty"`
	Tag      string   `json:"tag,omitempty"`
	Branch   string   `json:"branch,omitempty"`
	Float    bool     `json:"float,omitempty"`
	Root     string   `json:"root,omitempty"`
	Sparse   []string `json:"sparse,omitempty"`
	Optional bool     `json:"optional,omitempty"`
	// CheckedOut is the base36 commit id the nested copy held after the
	// sync; a different one later means the user moved it.
	CheckedOut string `json:"checked_out,omitempty"`
	AppliedAt  int64  `json:"applied_at,omitempty"`
	// Error is the reason the last sync could not bring the entry in
	// (for example no permission), "" when it succeeded. Kept so a cheap
	// list can say "no access" without a network call.
	Error string `json:"error,omitempty"`
	// NoAccess marks Error as a refusal of the external's server (not
	// logged in, no permission, or a project the user cannot see).
	NoAccess bool `json:"no_access,omitempty"`
}

// SamePin reports whether s and o pin the same version: the same commit
// for pinned entries (tag= and branch= are informational next to it), the
// same tag for tag-only ones, the same branch for floating ones.
func (s ExternalState) SamePin(o ExternalState) bool {
	switch {
	case s.Commit != "" || o.Commit != "":
		return s.Commit == o.Commit
	case s.Float || o.Float:
		return s.Float == o.Float && s.Branch == o.Branch
	default:
		return s.Tag == o.Tag
	}
}

// SameSource reports whether s and o check out the same thing: the same
// URL and root.
func (s ExternalState) SameSource(o ExternalState) bool {
	return s.URL == o.URL && s.Root == o.Root
}

// SameSparse reports whether s and o declare the same sparse set, ignoring
// order.
func (s ExternalState) SameSparse(o ExternalState) bool {
	a, b := slices.Clone(s.Sparse), slices.Clone(o.Sparse)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(slices.Compact(a), slices.Compact(b))
}

// External list states (ExternalInfo.State, docs/EXTERNALS.md 4.4).
const (
	ExternalStateOK            = "ok"
	ExternalStateMissing       = "missing"
	ExternalStateMoved         = "moved"
	ExternalStateModified      = "modified"
	ExternalStateNotPinned     = "not pinned"
	ExternalStateOptional      = "optional"
	ExternalStateNoAccess      = "no access"
	ExternalStateError         = "error"
	ExternalStateOutOfDate     = "out of date"
	ExternalStateOutsideSparse = "outside sparse"
)

// ExternalInfo is one external as `nipa externals` lists it.
type ExternalInfo struct {
	// Path is the mount path from the top working copy.
	Path string
	// URL is the URL as declared; Resolved the canonical clone URL.
	URL      string
	Resolved string
	Commit   string
	Tag      string
	Branch   string
	Float    bool
	Root     string
	Sparse   []string
	Optional bool
	// CheckedOut is the nested copy's commit, "" when not checked out;
	// Head describes its position (`branch main`, `commit x`, `tag "v1"`).
	CheckedOut string
	Head       string
	State      string
	Detail     string
	// Status is the nested copy's file status (only with Status asked).
	Status *Status
}

// Pin describes the declared pin: `commit x`, `tag "v1"` (not pinned),
// `branch main (floating)`.
func (i ExternalInfo) Pin() string {
	switch {
	case i.Commit != "":
		return "commit " + i.Commit
	case i.Float:
		return "branch " + i.Branch + " (floating)"
	case i.Tag != "":
		return "tag " + i.Tag
	default:
		return ""
	}
}
