package domain

import "fmt"

// Head kinds for Config.Head: detached at a tag (Name = tag name) or at a
// commit (Name = base36 commit id, `nipa switch --commit`).
const (
	HeadKindTag    = "tag"
	HeadKindCommit = "commit"
)

// HeadRef records a detached working-copy position: the pinned commit is the
// checkout, the marker only names where it came from.
type HeadRef struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// Describe names the detached position for messages: `tag "v1"` or
// `commit 4fz1k9q2ab`. An unknown kind (written by a newer client) is shown
// as `<kind> "<name>"`.
func (h *HeadRef) Describe() string {
	if h == nil {
		return ""
	}
	switch h.Kind {
	case HeadKindCommit:
		return "commit " + h.Name
	case HeadKindTag, "":
		return fmt.Sprintf("tag %q", h.Name)
	default:
		return fmt.Sprintf("%s %q", h.Kind, h.Name)
	}
}

type Config struct {
	Url    string   `json:"url"`
	Branch string   `json:"branch"`
	Sparse []string `json:"sparse,omitempty"`
	Head   *HeadRef `json:"head,omitempty"`
	// Root is the project folder the working copy shows as its root (nipa
	// clone --root), "" for none. A display copy: the local database's
	// working_root row is authoritative and LoadConfig/SaveConfig use it.
	Root string `json:"root,omitempty"`
}
