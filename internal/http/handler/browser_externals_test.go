package handler

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/http/model"
	"github.com/nipalab/nipa/internal/snow"
)

// externalsFixture is a parent project (default/default, id 1) declaring
// externals of default/engine (id 2, three commits) and default/secret
// (id 3), plus an off-server one and an absolute one naming this server.
type externalsFixture struct {
	env    *handlerTestEnv
	engine [3]*domain.PushResult
	secret *domain.PushResult
	parent *domain.PushResult
}

func newExternalsFixture(t *testing.T) *externalsFixture {
	t.Helper()
	env := newHandlerTestEnv(t)
	_, err := env.db.Exec(`INSERT INTO projects (id, org_id, slug, name) VALUES (2, 1, 'engine', 'Engine'), (3, 1, 'secret', 'Secret')`)
	require.NoError(t, err)
	_, err = env.db.Exec(`INSERT INTO branches (id, project_id, name, key, is_default) VALUES (2, 2, 'main', 'main', TRUE), (3, 3, 'main', 'main', TRUE)`)
	require.NoError(t, err)
	f := &externalsFixture{env: env}
	base := ""
	for i := range f.engine {
		f.engine[i] = env.seedProjectPush(t, 2, "main", base, map[string]string{"src/a.txt": strconv.Itoa(i)})
		base = f.engine[i].CommitID.Base36()
	}
	f.secret = env.seedProjectPush(t, 3, "main", "", map[string]string{"x.txt": "x"})
	f.parent = env.seedFiles(t, map[string]string{
		".nipaexternals":  f.declaration(f.engine[0].CommitID.Base36(), true),
		"vendor/keep.txt": "keep",
		"README":          "readme",
	})
	return f
}

// declaration is the parent's .nipaexternals with vendor/engine pinned at
// enginePin; withArt keeps the off-server floating external.
func (f *externalsFixture) declaration(enginePin string, withArt bool) string {
	decl := fmt.Sprintf("vendor/engine ../engine commit=%s root=src\n", enginePin) +
		fmt.Sprintf("vendor/secret /default/secret commit=%s\n", f.secret.CommitID.Base36()) +
		"lib http://example.com/default/engine tag=v1 optional\n"
	if withArt {
		decl += "art https://elsewhere.example/acme/art branch=main float\n"
	}
	return decl
}

func (f *externalsFixture) tree(t *testing.T, claims *domain.Claims, query map[string]string) (int, model.TreeResponse) {
	t.Helper()
	appCtx := browserAppCtx(claims, map[string]string{"org": "default", "project": "default"}, query)
	f.env.handler.GetTree(appCtx)
	resp, _ := appCtx.response.(model.TreeResponse)
	return appCtx.statusCode, resp
}

func (f *externalsFixture) commitDiff(t *testing.T, claims *domain.Claims, commit snow.ID) []model.ExternalChangeResponse {
	t.Helper()
	appCtx := browserAppCtx(claims, map[string]string{"org": "default", "project": "default", "commit": commit.Base36()}, nil)
	f.env.handler.GetCommitDiff(appCtx)
	require.Equal(t, http.StatusOK, appCtx.statusCode)
	return appCtx.response.(model.CommitDiffResponse).ExternalsChanged
}

func entryByName(entries []model.TreeEntryResponse, name string) *model.TreeEntryResponse {
	for i := range entries {
		if entries[i].Name == name {
			return &entries[i]
		}
	}
	return nil
}

func entryNames(entries []model.TreeEntryResponse) []string {
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name)
	}
	return names
}

func TestHandler_TreeListsExternals(t *testing.T) {
	f := newExternalsFixture(t)
	admin := &domain.Claims{UserID: f.env.userID, IsAdmin: true}

	status, root := f.tree(t, admin, map[string]string{"rev": "main"})
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, []string{"art", "lib", "vendor", ".nipaexternals", "README"}, entryNames(root.Entries),
		"externals sort with the directories")
	art := entryByName(root.Entries, "art")
	require.Equal(t, "external", art.Type)
	require.Equal(t, "external", art.Kind)
	require.Equal(t, &model.ExternalResponse{Path: "art", URL: "https://elsewhere.example/acme/art", Branch: "main", Float: true}, art.External,
		"an off-server external is not resolved")
	lib := entryByName(root.Entries, "lib")
	require.Equal(t, "default/engine", lib.External.Project, "an absolute URL naming the request's host is this server")
	require.Empty(t, lib.External.Rev, "an unknown tag browses the default branch")
	require.True(t, lib.External.Optional)
	require.Nil(t, root.External)
	require.Nil(t, entryByName(root.Entries, "vendor").External)

	status, vendor := f.tree(t, admin, map[string]string{"rev": "main", "path": "vendor", "history": "1"})
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, []string{"engine", "secret", "keep.txt"}, entryNames(vendor.Entries))
	engine := entryByName(vendor.Entries, "engine")
	require.Equal(t, &model.ExternalResponse{
		Path: "vendor/engine", URL: "../engine", Commit: f.engine[0].CommitID.Base36(), Root: "src",
		Project: "default/engine", Rev: f.engine[0].CommitID.Base36(), TargetPath: "src",
	}, engine.External)
	require.Nil(t, engine.LastCommit)
	require.NotNil(t, entryByName(vendor.Entries, "keep.txt").LastCommit, "history still applies to tracked entries")
	require.Equal(t, "default/secret", entryByName(vendor.Entries, "secret").External.Project)

	status, inside := f.tree(t, admin, map[string]string{"rev": "main", "path": "vendor/engine/sub/dir"})
	require.Equal(t, http.StatusOK, status, "a path inside an external is not a confusing 404")
	require.Empty(t, inside.Entries)
	require.Equal(t, "vendor/engine", inside.External.Path)
	require.Equal(t, "sub/dir", inside.External.SubPath)
	require.Equal(t, "default/engine", inside.External.Project)

	status, _ = f.tree(t, admin, map[string]string{"rev": "main", "path": "vendor/missing"})
	require.Equal(t, http.StatusNotFound, status)

	// The flat recursive listing has no externals.
	status, flat := f.tree(t, admin, map[string]string{"rev": "main", "recursive": "1"})
	require.Equal(t, http.StatusOK, status)
	require.Nil(t, entryByName(flat.Entries, "engine"))
}

func TestHandler_TreeExternalsRespectAccess(t *testing.T) {
	f := newExternalsFixture(t)
	ctx := context.Background()
	reader := func(name string, projects ...snow.ID) *domain.Claims {
		user := f.env.createUser(t, name, name+"@example.com")
		for _, id := range projects {
			_, err := f.env.pbacRepo.CreateRule(ctx, domain.PBACRule{UserID: &user.ID, OrgID: 1, ProjectID: &id, Permission: domain.PermissionRead})
			require.NoError(t, err)
		}
		return &domain.Claims{UserID: user.ID}
	}

	status, vendor := f.tree(t, reader("parent", 1), map[string]string{"rev": "main", "path": "vendor"})
	require.Equal(t, http.StatusOK, status)
	require.Empty(t, entryByName(vendor.Entries, "engine").External.Project, "no read access to the target: URL only")
	require.Empty(t, entryByName(vendor.Entries, "secret").External.Project)

	_, vendor = f.tree(t, reader("both", 1, 2), map[string]string{"rev": "main", "path": "vendor"})
	require.Equal(t, "default/engine", entryByName(vendor.Entries, "engine").External.Project)
	require.Empty(t, entryByName(vendor.Entries, "secret").External.Project)
}

func TestHandler_TreeExternalsUnderPathRules(t *testing.T) {
	f := newExternalsFixture(t)
	ctx := context.Background()
	parentID := snow.ID(1)
	only := func(prefixes ...string) *domain.Claims {
		user := f.env.createUser(t, "u"+strconv.Itoa(len(prefixes)), fmt.Sprintf("u%d@example.com", len(prefixes)))
		for _, p := range prefixes {
			_, err := f.env.pbacRepo.CreateRule(ctx, domain.PBACRule{UserID: &user.ID, OrgID: 1, ProjectID: &parentID, PathPrefix: p, Permission: domain.PermissionRead})
			require.NoError(t, err)
		}
		return &domain.Claims{UserID: user.ID}
	}

	// Without read access to .nipaexternals nothing is declared.
	vendorOnly := only("vendor")
	status, vendor := f.tree(t, vendorOnly, map[string]string{"rev": "main", "path": "vendor"})
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, []string{"keep.txt"}, entryNames(vendor.Entries))
	status, _ = f.tree(t, vendorOnly, map[string]string{"rev": "main", "path": "vendor/engine"})
	require.Equal(t, http.StatusNotFound, status)

	// With it, externals show where the reader may look.
	withFile := only("vendor", ".nipaexternals")
	_, root := f.tree(t, withFile, map[string]string{"rev": "main"})
	require.Equal(t, []string{"vendor", ".nipaexternals"}, entryNames(root.Entries), "art and lib are outside the reader's paths")
	_, vendor = f.tree(t, withFile, map[string]string{"rev": "main", "path": "vendor"})
	require.Equal(t, []string{"engine", "secret", "keep.txt"}, entryNames(vendor.Entries))
	status, inside := f.tree(t, withFile, map[string]string{"rev": "main", "path": "vendor/engine"})
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "vendor/engine", inside.External.Path)
	require.Empty(t, inside.External.SubPath)
}

func TestHandler_CommitDiffListsExternalsChanges(t *testing.T) {
	f := newExternalsFixture(t)
	admin := &domain.Claims{UserID: f.env.userID, IsAdmin: true}
	bump := f.env.seedPushTo(t, "main", f.parent.CommitID.Base36(), map[string]string{
		".nipaexternals": f.declaration(f.engine[2].CommitID.Base36(), false) + "new ../engine branch=main float\n",
	})

	changes := f.commitDiff(t, admin, bump.CommitID)
	require.Len(t, changes, 3)
	require.Equal(t, model.ExternalChangeResponse{Path: "art", URL: "https://elsewhere.example/acme/art", Old: "branch=main"}, changes[0])
	require.Equal(t, model.ExternalChangeResponse{Path: "new", URL: "../engine", New: "branch=main", Project: "default/engine"}, changes[1])
	engine := changes[2]
	require.Equal(t, "vendor/engine", engine.Path)
	require.Equal(t, f.engine[0].CommitID.Base36(), engine.Old)
	require.Equal(t, f.engine[2].CommitID.Base36(), engine.New)
	require.Equal(t, "default/engine", engine.Project)
	require.Equal(t, f.engine[0].CommitID.Base36(), engine.OldCommit)
	require.Equal(t, f.engine[2].CommitID.Base36(), engine.NewCommit)
	require.Len(t, engine.Commits, 2, "the commits after the old pin, up to the new one")
	require.Equal(t, f.engine[2].CommitID.Base36(), engine.Commits[0].ID)
	require.Equal(t, f.engine[1].CommitID.Base36(), engine.Commits[1].ID)
	require.False(t, engine.CommitsTruncated)

	// A reader of the parent who cannot read the target gets the pins only.
	reader := f.env.createUser(t, "reader", "reader@example.com")
	parentID := snow.ID(1)
	_, err := f.env.pbacRepo.CreateRule(context.Background(), domain.PBACRule{UserID: &reader.ID, OrgID: 1, ProjectID: &parentID, Permission: domain.PermissionRead})
	require.NoError(t, err)
	hidden := f.commitDiff(t, &domain.Claims{UserID: reader.ID}, bump.CommitID)
	require.Len(t, hidden, 3)
	require.Equal(t, model.ExternalChangeResponse{
		Path: "vendor/engine", URL: "../engine", Old: f.engine[0].CommitID.Base36(), New: f.engine[2].CommitID.Base36(),
	}, hidden[2])

	// A downgrade lists no commits; a hex pin of the same commit is no bump.
	down := f.env.seedPushTo(t, "main", bump.CommitID.Base36(), map[string]string{
		".nipaexternals": f.declaration(f.engine[1].CommitID.Base36(), false) + "new ../engine branch=main float\n",
	})
	changes = f.commitDiff(t, admin, down.CommitID)
	require.Len(t, changes, 1)
	require.Equal(t, "default/engine", changes[0].Project)
	require.Empty(t, changes[0].Commits)

	hex := f.env.seedPushTo(t, "main", down.CommitID.Base36(), map[string]string{
		".nipaexternals": f.declaration(f.engine[2].CommitHash.String(), false) + "new ../engine branch=main float\n",
	})
	changes = f.commitDiff(t, admin, hex.CommitID)
	require.Len(t, changes, 1)
	require.Len(t, changes[0].Commits, 1, "a hex pin resolves to its commit")
	require.Equal(t, f.engine[2].CommitHash.String(), changes[0].New, "the pin as written")
	require.Equal(t, f.engine[2].CommitID.Base36(), changes[0].NewCommit, "links use the resolved id")
	require.Equal(t, f.engine[2].CommitID.Base36(), changes[0].Commits[0].ID)
	_, vendor := f.tree(t, admin, map[string]string{"rev": "main", "path": "vendor"})
	require.Equal(t, f.engine[2].CommitID.Base36(), entryByName(vendor.Entries, "engine").External.Rev,
		"the tree links a hex pin by its commit id")

	// Re-pointing to another project: the old pin is not resolved in the new
	// target, and no commits are listed.
	moved := f.env.seedPushTo(t, "main", hex.CommitID.Base36(), map[string]string{
		".nipaexternals": strings.Replace(f.declaration(f.engine[2].CommitHash.String(), false),
			"vendor/engine ../engine commit="+f.engine[2].CommitHash.String(),
			"vendor/engine ../secret commit="+f.secret.CommitID.Base36(), 1) + "new ../engine branch=main float\n",
	})
	changes = f.commitDiff(t, admin, moved.CommitID)
	require.Len(t, changes, 1)
	require.Equal(t, "default/secret", changes[0].Project)
	require.Empty(t, changes[0].OldCommit)
	require.Equal(t, f.secret.CommitID.Base36(), changes[0].NewCommit)
	require.Empty(t, changes[0].Commits)

	// A diff without the file has no externals_changed.
	other := f.env.seedPushTo(t, "main", moved.CommitID.Base36(), map[string]string{"README": "changed"})
	require.Nil(t, f.commitDiff(t, admin, other.CommitID))
}

func TestHandler_MergeRequestDiffListsExternalsChanges(t *testing.T) {
	f := newExternalsFixture(t)
	admin := &domain.Claims{UserID: f.env.userID, IsAdmin: true}
	f.env.createBranch(t, "bump", "main")
	f.env.seedPushTo(t, "bump", f.parent.CommitID.Base36(), map[string]string{
		".nipaexternals": f.declaration(f.engine[1].CommitID.Base36(), true),
	})
	appCtx := &fakeAppContext{
		claims:         admin,
		pathParameters: map[string]string{"org": "default", "project": "default"},
		body:           []byte(`{"title":"Bump engine","source_branch":"bump","target_branch":"main"}`),
	}
	f.env.handler.CreateMergeRequest(appCtx)
	require.Equal(t, http.StatusOK, appCtx.statusCode)
	number := appCtx.response.(model.MergeRequestResponse).Number

	appCtx = &fakeAppContext{claims: admin, pathParameters: map[string]string{
		"org": "default", "project": "default", "id": strconv.FormatInt(number, 10),
	}}
	f.env.handler.MergeRequestDiff(appCtx)
	require.Equal(t, http.StatusOK, appCtx.statusCode)
	changes := appCtx.response.(model.MergeRequestDiffResponse).ExternalsChanged
	require.Len(t, changes, 1)
	require.Equal(t, "vendor/engine", changes[0].Path)
	require.Len(t, changes[0].Commits, 1)
	require.Equal(t, f.engine[1].CommitID.Base36(), changes[0].Commits[0].ID)
}

func TestHandler_TreeExternalWithUnknownPin(t *testing.T) {
	f := newExternalsFixture(t)
	admin := &domain.Claims{UserID: f.env.userID, IsAdmin: true}
	// A commit of another project is no commit of default/engine.
	f.env.seedPushTo(t, "main", f.parent.CommitID.Base36(), map[string]string{
		".nipaexternals": f.declaration(f.secret.CommitID.Base36(), true),
	})
	status, vendor := f.tree(t, admin, map[string]string{"rev": "main", "path": "vendor"})
	require.Equal(t, http.StatusOK, status)
	engine := entryByName(vendor.Entries, "engine").External
	require.Equal(t, "default/engine", engine.Project)
	require.True(t, engine.PinNotFound)
	require.Empty(t, engine.Rev, "no revision to link to")
	require.Equal(t, f.secret.CommitID.Base36(), engine.Commit, "the pin as written")
	require.False(t, entryByName(vendor.Entries, "secret").External.PinNotFound)
}
