package handler

import (
	"sort"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/http"
	"github.com/nipalab/nipa/internal/http/model"
	"github.com/nipalab/nipa/internal/usecase"
)

// externalKind marks tree entries that are externals (docs/EXTERNALS.md 4.9.2).
const externalKind = "external"

// externalsOrigin locates the requested project for resolving its
// externals' URLs: relative ones against its org, absolute ones naming the
// host the request reached are on this server.
func externalsOrigin(appCtx http.AppContext, org *domain.Organization, project *domain.Project) usecase.ExternalsOrigin {
	origin := usecase.ExternalsOrigin{Org: org.Slug, Project: project.Slug}
	if req := appCtx.Request(); req != nil {
		origin.Host = req.Host
	}
	return origin
}

func toExternalResponse(ext usecase.TreeExternal) *model.ExternalResponse {
	e := ext.Target.Entry
	resp := &model.ExternalResponse{
		Path:     ext.Path,
		URL:      e.URL,
		Commit:   e.Commit,
		Tag:      e.Tag,
		Branch:   e.Branch,
		Float:    e.Float,
		Root:     e.Root,
		Optional: e.Optional,
		SubPath:  ext.SubPath,
	}
	if ext.Target.ProjectID != 0 {
		resp.Project = ext.Target.Org + "/" + ext.Target.Project
		resp.Rev = ext.Target.Rev
		resp.TargetPath = ext.Target.Path
		resp.PinNotFound = ext.Target.PinNotFound
	}
	return resp
}

// toTreeListingResponse renders a listing with its externals: an external
// whose path the parent still tracks annotates that entry, the others are
// added as entries of type "external", sorted with the directories.
func toTreeListingResponse(path string, listing *usecase.TreeListing) model.TreeResponse {
	resp := toTreeResponse(path, listing.Node)
	if len(listing.Externals) > 0 {
		byName := make(map[string]int, len(resp.Entries))
		for i, e := range resp.Entries {
			byName[e.Name] = i
		}
		for _, ext := range listing.Externals {
			if i, ok := byName[ext.Name]; ok {
				resp.Entries[i].Kind = externalKind
				resp.Entries[i].External = toExternalResponse(ext)
				continue
			}
			resp.Entries = append(resp.Entries, model.TreeEntryResponse{
				Name:     ext.Name,
				Path:     ext.Path,
				Type:     externalKind,
				Kind:     externalKind,
				External: toExternalResponse(ext),
			})
		}
		sortTreeEntries(resp.Entries)
	}
	if listing.Inside != nil {
		resp.External = toExternalResponse(*listing.Inside)
	}
	return resp
}

// sortTreeEntries puts directories and externals first, then files, each
// by name.
func sortTreeEntries(entries []model.TreeEntryResponse) {
	folder := func(e model.TreeEntryResponse) bool { return e.Type != "file" }
	sort.SliceStable(entries, func(i, j int) bool {
		if folder(entries[i]) != folder(entries[j]) {
			return folder(entries[i])
		}
		return entries[i].Name < entries[j].Name
	})
}

func toExternalChangeResponses(changes []usecase.ExternalPinChange) []model.ExternalChangeResponse {
	if len(changes) == 0 {
		return nil
	}
	out := make([]model.ExternalChangeResponse, 0, len(changes))
	for _, c := range changes {
		resp := model.ExternalChangeResponse{Path: c.Path, URL: c.URL, Old: c.Old, New: c.New, CommitsTruncated: c.CommitsTruncated}
		if c.Target.ProjectID != 0 {
			resp.Project = c.Target.Org + "/" + c.Target.Project
		}
		if c.OldCommit != 0 {
			resp.OldCommit = c.OldCommit.Base36()
		}
		if c.NewCommit != 0 {
			resp.NewCommit = c.NewCommit.Base36()
		}
		for _, commit := range c.Commits {
			resp.Commits = append(resp.Commits, toCommitResponse(commit))
		}
		out = append(out, resp)
	}
	return out
}
