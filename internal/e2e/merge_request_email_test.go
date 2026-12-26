package e2e

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	serverDomain "github.com/nipalab/nipa/internal/domain"
	"github.com/nipalab/nipa/internal/mail"
	"github.com/nipalab/nipa/internal/repository/sqlite"
	"github.com/nipalab/nipa/internal/serverapp"
	"github.com/nipalab/nipa/internal/snow"
	serverusecase "github.com/nipalab/nipa/internal/usecase"
)

// TestEndToEnd_MergeRequestEmailFollowsAccess comments on a merge request while
// its participants lose, keep or never had the right to read it.
func TestEndToEnd_MergeRequestEmailFollowsAccess(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dbConn := openTestDB(t)
	sender := &countingSender{}
	mails := mail.NewDispatcher(sqlite.NewEmailRepository(dbConn), sender, mail.DispatcherConfig{PollInterval: time.Hour})
	host, uc := startTestServerWithUsecases(t, dbConn, func(d *serverapp.UsecaseDeps) {
		d.EmailDispatcher = mails
		d.Config.EmailBaseURL = "https://nipa.example"
	})
	mails.Start()
	t.Cleanup(func() {
		stop, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		_ = mails.Stop(stop)
	})
	client, _ := newLoggedInClient(t, host)
	base := mrBenchPush(t, ctx, client, "main", "", "seed", map[string]string{"art/a.txt": "one\n"}, nil)
	_, err := client.CreateBranch(ctx, e2eOrgSlug, e2eProjectSlug, "feature", "main", "", "")
	require.NoError(t, err)
	mrBenchPush(t, ctx, client, "feature", base, "change", map[string]string{"secret/plan.txt": "launch\n"}, nil)

	const (
		direct, grouped, owner, artist = snow.ID(70), snow.ID(71), snow.ID(72), snow.ID(73)
	)
	for id, name := range map[snow.ID]string{direct: "direct", grouped: "grouped", owner: "owner", artist: "artist"} {
		_, err := dbConn.ExecContext(ctx, `INSERT INTO users (id, name, email, password) VALUES (?, ?, ?, '')`, id.Int64(), name, name+"@example.com")
		require.NoError(t, err)
	}
	// Everything below happens as this admin, who may read all of it.
	super := serverDomain.ContextWithClaim(ctx, serverDomain.Claims{UserID: 1, IsAdmin: true, IsSuperAdmin: true})
	org, project, err := uc.Common.ResolveBySlug(ctx, e2eOrgSlug, e2eProjectSlug)
	require.NoError(t, err)
	grant := func(user, group *snow.ID, prefix string) *serverDomain.PBACRule {
		t.Helper()
		rule, err := uc.Permission.CreateRule(super, serverDomain.PBACRule{
			UserID: user, GroupID: group, OrgID: org.ID, ProjectID: &project.ID, PathPrefix: prefix, Permission: serverDomain.PermissionRead,
		})
		require.NoError(t, err)
		return rule
	}
	id := func(v snow.ID) *snow.ID { return &v }
	directRule := grant(id(direct), nil, "")
	artistRule := grant(id(artist), nil, "art")
	group, err := uc.Group.Create(super, org.ID, "team", "")
	require.NoError(t, err)
	grant(nil, &group.ID, "")
	require.NoError(t, uc.Group.AddMember(super, org.ID, group.ID, grouped))
	require.NoError(t, uc.Org.AddMember(super, org.ID, owner, serverDomain.OrgRoleOwner))

	inbox := func(n int) map[string]mail.Message {
		t.Helper()
		require.Eventually(t, func() bool { return sender.count() >= n }, 10*time.Second, 20*time.Millisecond)
		sender.mu.Lock()
		defer sender.mu.Unlock()
		out := map[string]mail.Message{}
		for _, msg := range sender.sent {
			out[msg.To[0]] = msg
		}
		sender.sent = nil
		require.Len(t, out, n)
		return out
	}
	addresses := func(m map[string]mail.Message) []string {
		out := make([]string, 0, len(m))
		for to := range m {
			out = append(out, to)
		}
		sort.Strings(out)
		return out
	}

	mr, err := uc.MergeRequest.Create(super, project.ID, serverusecase.CreateMergeRequestInput{
		Title: "Plan", SourceBranch: "feature", TargetBranch: "main",
		ReviewerIDs: []snow.ID{direct, grouped, owner, artist},
	})
	require.NoError(t, err)
	inbox(4)
	comment := func(body, path string) {
		t.Helper()
		c := serverusecase.ThreadComment{Body: body, FilePath: path}
		if path != "" {
			line := 1
			c.NewLine = &line
		}
		_, err := uc.MergeRequestReview.AddComment(super, project.ID, mr.Number, c)
		require.NoError(t, err)
	}

	comment("Looks good\nto me", "")
	first := inbox(4)
	require.Contains(t, first["artist@example.com"].Text, "> Looks good\n> to me\n")

	comment("Rocket goes up on Monday", "secret/plan.txt")
	second := inbox(4)
	for _, to := range []string{"direct@example.com", "grouped@example.com", "owner@example.com"} {
		require.Contains(t, second[to].Text, "File: secret/plan.txt, line 1\n")
		require.Contains(t, second[to].Text, "> Rocket goes up on Monday\n")
	}
	for _, part := range []string{second["artist@example.com"].Text, second["artist@example.com"].HTML, second["artist@example.com"].Subject} {
		require.NotContains(t, part, "Rocket")
		require.NotContains(t, part, "secret")
	}
	// The API agrees: the artist does not get the inline thread either.
	threads, err := uc.MergeRequestReview.Threads(serverDomain.ContextWithClaim(ctx, serverDomain.Claims{UserID: artist}), project.ID, mr.Number, nil)
	require.NoError(t, err)
	require.Len(t, threads, 1)

	require.NoError(t, uc.Permission.DeleteRule(super, project.ID, directRule.ID))
	comment("one", "")
	require.Equal(t, []string{"artist@example.com", "grouped@example.com", "owner@example.com"}, addresses(inbox(3)))

	require.NoError(t, uc.Group.RemoveMember(super, org.ID, group.ID, grouped))
	require.NoError(t, uc.Org.RemoveMember(super, org.ID, owner))
	comment("two", "")
	require.Equal(t, []string{"artist@example.com"}, addresses(inbox(1)))

	require.NoError(t, uc.Permission.DeleteRule(super, project.ID, artistRule.ID))
	comment("three", "")
	var rows int
	require.NoError(t, dbConn.QueryRowContext(ctx, `SELECT COUNT(*) FROM email_deliveries`).Scan(&rows))
	require.Equal(t, 4+4+4+3+1, rows, "nobody is left to mail")

	// A project default opens the project to everybody again.
	_, err = uc.Permission.SetPathPermission(super, project.ID, "", serverDomain.PermissionRead)
	require.NoError(t, err)
	comment("four", "secret/plan.txt")
	last := inbox(4)
	require.Contains(t, last["direct@example.com"].Text, "> four\n")
}
