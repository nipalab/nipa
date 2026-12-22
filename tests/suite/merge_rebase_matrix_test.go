package suite_test

import (
	"fmt"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type commitDiffJSON struct {
	Files []struct {
		Path string `json:"path"`
	} `json:"files"`
}

func commitDiffPaths(org, project, commitID string) []string {
	GinkgoHelper()
	var out commitDiffJSON
	api.do(http.MethodGet, fmt.Sprintf("/orgs/%s/projects/%s/commits/%s/diff", org, project, commitID), nil, &out, true)
	paths := make([]string, 0, len(out.Files))
	for _, file := range out.Files {
		paths = append(paths, file.Path)
	}
	return paths
}

func assertCommitHasFiles(org, project, commitID, message string) {
	GinkgoHelper()
	Expect(commitDiffPaths(org, project, commitID)).NotTo(BeEmpty(), "commit %s %q must show files", commitID, message)
}

func assertAllMainCommitsHaveFiles(org, project, dir string) {
	GinkgoHelper()
	var log logJSON
	runJSONInto(dir, &log, "log", "--json")
	Expect(log.Commits).NotTo(BeEmpty())
	for _, commit := range log.Commits {
		assertCommitHasFiles(org, project, commit.ID, commit.Message)
	}
}

func mainHeadID(dir string) string {
	GinkgoHelper()
	var log logJSON
	runJSONInto(dir, &log, "log", "--json")
	Expect(log.Commits).NotTo(BeEmpty())
	return log.Commits[0].ID
}

var _ = Describe("nipa merge and rebase matrix", func() {
	It("merges deletions and non-overlapping text edits", func() {
		project := newProject("merge-delete-text")
		seedRepo(orgSlug, project, map[string][]byte{
			"base.txt": []byte("base\n"),
			"text.txt": []byte("1\n2\n3\n4\n5\n"),
			"gone.txt": []byte("gone\n"),
		}, "seed")
		url := repoURLFor(orgSlug, project)
		dir := cloneRepo(workspace(), url, "work")

		Expect(runNipa(dir, "branch", "-c", "feature").ExitCode).To(Equal(0))
		writeText(dir, "feature.txt", "feature\n")
		writeText(dir, "text.txt", "1\n2\n3\n4\nfive-feature\n")
		removePath(dir, "gone.txt")
		Expect(runNipa(dir, "add", "feature.txt", "text.txt", "gone.txt").ExitCode).To(Equal(0))
		Expect(pushRepo(dir, "feature work").ExitCode).To(Equal(0))

		Expect(runNipa(dir, "switch", "main").ExitCode).To(Equal(0))
		writeText(dir, "main.txt", "main\n")
		writeText(dir, "text.txt", "one-main\n2\n3\n4\n5\n")
		Expect(runNipa(dir, "add", "main.txt", "text.txt").ExitCode).To(Equal(0))
		Expect(pushRepo(dir, "main work").ExitCode).To(Equal(0))

		res := runNipa(dir, "merge", "-m", uniqueMessage("merge feature"), "feature")
		Expect(res.ExitCode).To(Equal(0), res.Output())
		Expect(res.Output()).To(ContainSubstring("Merge committed"))
		Expect(readText(dir, "base.txt")).To(Equal("base\n"))
		Expect(readText(dir, "feature.txt")).To(Equal("feature\n"))
		Expect(readText(dir, "main.txt")).To(Equal("main\n"))
		Expect(readText(dir, "text.txt")).To(Equal("one-main\n2\n3\n4\nfive-feature\n"))
		Expect(fileExists(dir, "gone.txt")).To(BeFalse())
		assertCleanStatus(dir)

		var log logJSON
		runJSONInto(dir, &log, "log", "--json")
		Expect(log.Commits[0].ParentIDs).To(HaveLen(2))
		assertCommitHasFiles(orgSlug, project, log.Commits[0].ID, log.Commits[0].Message)
	})

	It("reports a merge where both sides made the same change as up to date", func() {
		project := newProject("merge-identical")
		seedRepo(orgSlug, project, map[string][]byte{"same.txt": []byte("base\n")}, "seed")
		url := repoURLFor(orgSlug, project)
		dir := cloneRepo(workspace(), url, "work")

		Expect(runNipa(dir, "branch", "-c", "feature").ExitCode).To(Equal(0))
		writeText(dir, "same.txt", "same\n")
		Expect(runNipa(dir, "add", "same.txt").ExitCode).To(Equal(0))
		Expect(pushRepo(dir, "feature same").ExitCode).To(Equal(0))

		Expect(runNipa(dir, "switch", "main").ExitCode).To(Equal(0))
		writeText(dir, "same.txt", "same\n")
		Expect(runNipa(dir, "add", "same.txt").ExitCode).To(Equal(0))
		Expect(pushRepo(dir, "main same").ExitCode).To(Equal(0))
		before := mainHeadID(dir)

		res := runNipa(dir, "merge", "feature")
		Expect(res.ExitCode).To(Equal(0), res.Output())
		Expect(res.Output()).To(ContainSubstring("Already up to date"))
		Expect(mainHeadID(dir)).To(Equal(before), "no empty merge commit is created")
		assertCleanStatus(dir)
	})

	It("handles add/add conflicts with dry-run, abort and repeated merge refusal", func() {
		project := newProject("merge-add-add")
		seedRepo(orgSlug, project, map[string][]byte{"base.txt": []byte("base\n")}, "seed")
		url := repoURLFor(orgSlug, project)
		dir := cloneRepo(workspace(), url, "work")

		Expect(runNipa(dir, "branch", "-c", "feature").ExitCode).To(Equal(0))
		writeText(dir, "conflict.txt", "feature\n")
		Expect(runNipa(dir, "add", "conflict.txt").ExitCode).To(Equal(0))
		Expect(pushRepo(dir, "feature add").ExitCode).To(Equal(0))

		Expect(runNipa(dir, "switch", "main").ExitCode).To(Equal(0))
		writeText(dir, "conflict.txt", "main\n")
		Expect(runNipa(dir, "add", "conflict.txt").ExitCode).To(Equal(0))
		Expect(pushRepo(dir, "main add").ExitCode).To(Equal(0))

		var plan planJSON
		runJSONInto(dir, &plan, "merge", "--dry-run", "--json", "feature")
		Expect(plan.Conflicts).To(ContainElement("conflict.txt"))
		Expect(readText(dir, "conflict.txt")).To(Equal("main\n"), "dry-run must not write conflict markers")
		assertCleanStatus(dir)
		Expect(runNipa(dir, "merge", "--abort").ExitCode).NotTo(Equal(0))

		conflict := runNipa(dir, "merge", "feature")
		Expect(conflict.ExitCode).NotTo(Equal(0))
		Expect(conflict.Output()).To(ContainSubstring("conflict.txt"))
		inProgress := runNipa(dir, "merge", "feature")
		Expect(inProgress.ExitCode).NotTo(Equal(0))
		Expect(inProgress.Output()).To(ContainSubstring("already in progress"))

		abort := runNipa(dir, "merge", "--abort")
		Expect(abort.ExitCode).To(Equal(0), abort.Output())
		Expect(readText(dir, "conflict.txt")).To(Equal("main\n"))
		assertCleanStatus(dir)
	})

	It("rejects invalid merge combinations and states", func() {
		project := newProject("merge-errors")
		seedRepo(orgSlug, project, map[string][]byte{"base.txt": []byte("base\n")}, "seed")
		url := repoURLFor(orgSlug, project)
		parent := workspace()
		dir := cloneRepo(parent, url, "work")

		abort := runNipa(dir, "merge", "--abort")
		Expect(abort.ExitCode).NotTo(Equal(0))
		Expect(abort.Output()).To(ContainSubstring("no merge in progress"))

		both := runNipa(dir, "merge", "--ff-only", "--no-ff", "main")
		Expect(both.ExitCode).NotTo(Equal(0))
		Expect(both.Output()).To(ContainSubstring("mutually exclusive"))

		dryAbort := runNipa(dir, "merge", "--dry-run", "--abort", "main")
		Expect(dryAbort.ExitCode).NotTo(Equal(0))
		Expect(dryAbort.Output()).To(ContainSubstring("--dry-run cannot be combined with --abort"))

		writeText(dir, "staged.txt", "staged\n")
		Expect(runNipa(dir, "add", "staged.txt").ExitCode).To(Equal(0))
		staged := runNipa(dir, "merge", "main")
		Expect(staged.ExitCode).NotTo(Equal(0))
		Expect(staged.Output()).To(ContainSubstring("staged changes"))

		detached := cloneRepo(parent, url, "detached")
		Expect(runNipa(detached, "tag", "-c", "v1.0.0").ExitCode).To(Equal(0))
		Expect(runNipa(detached, "switch", "--tag", "v1.0.0").ExitCode).To(Equal(0))
		atTag := runNipa(detached, "merge", "main")
		Expect(atTag.ExitCode).NotTo(Equal(0))
		Expect(atTag.Output()).To(ContainSubstring("HEAD is detached"))
	})

	It("rebases after the source merged the target and the target moved without empty commits", func() {
		project := newProject("mr-rebase-catchup-moved")
		seedRepo(orgSlug, project, map[string][]byte{"base.txt": []byte("base\n")}, "seed")
		url := repoURLFor(orgSlug, project)
		dir := cloneRepo(workspace(), url, "work")

		Expect(runNipa(dir, "branch", "-c", "feature").ExitCode).To(Equal(0))
		writeText(dir, "feature.txt", "feature\n")
		Expect(runNipa(dir, "add", "feature.txt").ExitCode).To(Equal(0))
		featureMessage := uniqueMessage("feature commit")
		Expect(pushRepo(dir, featureMessage).ExitCode).To(Equal(0))
		Expect(runNipa(dir, "mr", "create", "--title", uniqueMessage("Rebase catch-up")).ExitCode).To(Equal(0))

		Expect(runNipa(dir, "switch", "main").ExitCode).To(Equal(0))
		writeText(dir, "main.txt", "main\n")
		Expect(runNipa(dir, "add", "main.txt").ExitCode).To(Equal(0))
		Expect(pushRepo(dir, "main add").ExitCode).To(Equal(0))

		Expect(runNipa(dir, "switch", "feature").ExitCode).To(Equal(0))
		catchUp := runNipa(dir, "merge", "-m", uniqueMessage("catch up main"), "main")
		Expect(catchUp.ExitCode).To(Equal(0), catchUp.Output())
		var featureLog logJSON
		runJSONInto(dir, &featureLog, "log", "--json")
		Expect(featureLog.Commits[0].ParentIDs).To(HaveLen(2))

		Expect(runNipa(dir, "switch", "main").ExitCode).To(Equal(0))
		writeText(dir, "main2.txt", "main2\n")
		Expect(runNipa(dir, "add", "main2.txt").ExitCode).To(Equal(0))
		Expect(pushRepo(dir, "main add two").ExitCode).To(Equal(0))

		merge := runNipa(dir, "mr", "merge", "1", "--strategy", "rebase")
		Expect(merge.ExitCode).To(Equal(0), merge.Output())

		fresh := cloneRepo(workspace(), url, "fresh")
		Expect(readText(fresh, "base.txt")).To(Equal("base\n"))
		Expect(readText(fresh, "feature.txt")).To(Equal("feature\n"))
		Expect(readText(fresh, "main.txt")).To(Equal("main\n"))
		Expect(readText(fresh, "main2.txt")).To(Equal("main2\n"))

		var log logJSON
		runJSONInto(fresh, &log, "log", "--json")
		Expect(log.Commits[0].Message).To(ContainSubstring(featureMessage), "the source merge commit replay is skipped")
		Expect(log.Commits[0].ParentIDs).To(HaveLen(1))
		for _, commit := range log.Commits {
			Expect(commit.Message).NotTo(ContainSubstring("catch up main"), "the empty merge replay is not landed")
		}
		assertAllMainCommitsHaveFiles(orgSlug, project, fresh)
	})

	It("fast-forwards a rebase when the source merged the target and the target did not move", func() {
		project := newProject("mr-rebase-catchup-ff")
		seedRepo(orgSlug, project, map[string][]byte{"base.txt": []byte("base\n")}, "seed")
		url := repoURLFor(orgSlug, project)
		dir := cloneRepo(workspace(), url, "work")

		Expect(runNipa(dir, "branch", "-c", "feature").ExitCode).To(Equal(0))
		writeText(dir, "feature.txt", "feature\n")
		Expect(runNipa(dir, "add", "feature.txt").ExitCode).To(Equal(0))
		Expect(pushRepo(dir, "feature commit").ExitCode).To(Equal(0))
		Expect(runNipa(dir, "mr", "create", "--title", uniqueMessage("Rebase catch-up ff")).ExitCode).To(Equal(0))

		Expect(runNipa(dir, "switch", "main").ExitCode).To(Equal(0))
		writeText(dir, "main.txt", "main\n")
		Expect(runNipa(dir, "add", "main.txt").ExitCode).To(Equal(0))
		Expect(pushRepo(dir, "main add").ExitCode).To(Equal(0))
		Expect(runNipa(dir, "switch", "feature").ExitCode).To(Equal(0))
		Expect(runNipa(dir, "merge", "-m", uniqueMessage("catch up main"), "main").ExitCode).To(Equal(0))

		merge := runNipa(dir, "mr", "merge", "1", "--strategy", "rebase")
		Expect(merge.ExitCode).To(Equal(0), merge.Output())

		fresh := cloneRepo(workspace(), url, "fresh")
		var log logJSON
		runJSONInto(fresh, &log, "log", "--json")
		Expect(log.Commits[0].ParentIDs).To(HaveLen(2), "fast-forward lands the source merge commit")
		assertAllMainCommitsHaveFiles(orgSlug, project, fresh)
	})

	for _, strategy := range []string{"merge", "squash"} {
		strategy := strategy
		It("merges a source that already merged the moving target with strategy "+strategy, func() {
			project := newProject("mr-catchup-" + strategy)
			seedRepo(orgSlug, project, map[string][]byte{"base.txt": []byte("base\n")}, "seed")
			url := repoURLFor(orgSlug, project)
			dir := cloneRepo(workspace(), url, "work")

			Expect(runNipa(dir, "branch", "-c", "feature").ExitCode).To(Equal(0))
			writeText(dir, "feature.txt", "feature\n")
			Expect(runNipa(dir, "add", "feature.txt").ExitCode).To(Equal(0))
			Expect(pushRepo(dir, "feature commit").ExitCode).To(Equal(0))
			Expect(runNipa(dir, "mr", "create", "--title", uniqueMessage("Catch-up "+strategy)).ExitCode).To(Equal(0))

			Expect(runNipa(dir, "switch", "main").ExitCode).To(Equal(0))
			writeText(dir, "main.txt", "main\n")
			Expect(runNipa(dir, "add", "main.txt").ExitCode).To(Equal(0))
			Expect(pushRepo(dir, "main add").ExitCode).To(Equal(0))
			Expect(runNipa(dir, "switch", "feature").ExitCode).To(Equal(0))
			Expect(runNipa(dir, "merge", "-m", uniqueMessage("catch up main"), "main").ExitCode).To(Equal(0))
			Expect(runNipa(dir, "switch", "main").ExitCode).To(Equal(0))
			writeText(dir, "main2.txt", "main2\n")
			Expect(runNipa(dir, "add", "main2.txt").ExitCode).To(Equal(0))
			Expect(pushRepo(dir, "main add two").ExitCode).To(Equal(0))

			merge := runNipa(dir, "mr", "merge", "1", "--strategy", strategy)
			Expect(merge.ExitCode).To(Equal(0), merge.Output())

			fresh := cloneRepo(workspace(), url, "fresh")
			Expect(readText(fresh, "base.txt")).To(Equal("base\n"))
			Expect(readText(fresh, "feature.txt")).To(Equal("feature\n"))
			Expect(readText(fresh, "main.txt")).To(Equal("main\n"))
			Expect(readText(fresh, "main2.txt")).To(Equal("main2\n"))
			var log logJSON
			runJSONInto(fresh, &log, "log", "--json")
			if strategy == "merge" {
				Expect(log.Commits[0].ParentIDs).To(HaveLen(2))
			} else {
				Expect(log.Commits[0].ParentIDs).To(HaveLen(1))
			}
			assertAllMainCommitsHaveFiles(orgSlug, project, fresh)
		})
	}

	for _, strategy := range []string{"ff", "merge", "squash", "rebase"} {
		strategy := strategy
		It("merges identical changes with strategy "+strategy+" without an empty commit", func() {
			project := newProject("mr-identical-" + strategy)
			seedRepo(orgSlug, project, map[string][]byte{"base.txt": []byte("base\n")}, "seed")
			url := repoURLFor(orgSlug, project)
			dir := cloneRepo(workspace(), url, "work")

			Expect(runNipa(dir, "branch", "-c", "feature").ExitCode).To(Equal(0))
			writeText(dir, "same.txt", "same\n")
			Expect(runNipa(dir, "add", "same.txt").ExitCode).To(Equal(0))
			Expect(pushRepo(dir, "feature same").ExitCode).To(Equal(0))
			Expect(runNipa(dir, "mr", "create", "--title", uniqueMessage("Identical "+strategy)).ExitCode).To(Equal(0))

			seedRepo(orgSlug, project, map[string][]byte{"same.txt": []byte("same\n")}, "main same")
			beforeDir := cloneRepo(workspace(), url, "before")
			before := mainHeadID(beforeDir)

			res := runNipa(dir, "mr", "merge", "1", "--strategy", strategy)
			if strategy == "ff" {
				Expect(res.ExitCode).To(Equal(2))
				Expect(res.Output()).To(ContainSubstring("source branch is behind"))
			} else {
				Expect(res.ExitCode).To(Equal(0), res.Output())
				fresh := cloneRepo(workspace(), url, "fresh")
				Expect(readText(fresh, "same.txt")).To(Equal("same\n"))
				Expect(mainHeadID(fresh)).To(Equal(before), "no empty commit is landed")
				assertAllMainCommitsHaveFiles(orgSlug, project, fresh)
			}
		})
	}

	It("refuses conflicting merges for merge, squash and rebase without moving the target", func() {
		project := newProject("mr-conflict-matrix")
		seedRepo(orgSlug, project, map[string][]byte{"a.txt": []byte("base\n")}, "seed")
		url := repoURLFor(orgSlug, project)
		dir := cloneRepo(workspace(), url, "work")

		Expect(runNipa(dir, "branch", "-c", "feature").ExitCode).To(Equal(0))
		writeText(dir, "a.txt", "feature\n")
		Expect(runNipa(dir, "add", "a.txt").ExitCode).To(Equal(0))
		Expect(pushRepo(dir, "feature edit").ExitCode).To(Equal(0))
		Expect(runNipa(dir, "mr", "create", "--title", uniqueMessage("Conflict matrix")).ExitCode).To(Equal(0))
		seedRepo(orgSlug, project, map[string][]byte{"a.txt": []byte("main\n")}, "main edit")
		before := mainHeadID(cloneRepo(workspace(), url, "before"))

		for _, strategy := range []string{"merge", "squash", "rebase"} {
			res := runNipa(dir, "mr", "merge", "1", "--strategy", strategy)
			Expect(res.ExitCode).To(Equal(2), strategy)
			Expect(res.Output()).To(ContainSubstring("merge conflicts in a.txt"), strategy)
			fresh := cloneRepo(workspace(), url, "fresh-"+strategy)
			Expect(mainHeadID(fresh)).To(Equal(before), "a conflicting %s merge must not move the target", strategy)
		}
	})

	for _, strategy := range []string{"ff", "merge", "squash", "rebase"} {
		strategy := strategy
		It("deletes the source branch and removes deleted files with strategy "+strategy, func() {
			project := newProject("mr-delete-" + strategy)
			seedRepo(orgSlug, project, map[string][]byte{
				"keep.txt": []byte("keep\n"),
				"gone.txt": []byte("gone\n"),
			}, "seed")
			url := repoURLFor(orgSlug, project)
			dir := cloneRepo(workspace(), url, "work")

			Expect(runNipa(dir, "branch", "-c", "feature").ExitCode).To(Equal(0))
			writeBytes(dir, "feature.bin", []byte{0, 1, 2, 3, 4})
			removePath(dir, "gone.txt")
			Expect(runNipa(dir, "add", "feature.bin", "gone.txt").ExitCode).To(Equal(0))
			Expect(pushRepo(dir, "feature work").ExitCode).To(Equal(0))
			Expect(runNipa(dir, "mr", "create", "--title", uniqueMessage("Delete matrix "+strategy)).ExitCode).To(Equal(0))
			if strategy != "ff" {
				seedRepo(orgSlug, project, map[string][]byte{"main.txt": []byte("main\n")}, "main work")
			}

			res := runNipa(dir, "mr", "merge", "1", "--strategy", strategy, "--delete-source")
			Expect(res.ExitCode).To(Equal(0), res.Output())

			branches := runNipa(dir, "branch", "-a")
			Expect(branches.Output()).NotTo(ContainSubstring("feature"))
			fresh := cloneRepo(workspace(), url, "fresh")
			Expect(readText(fresh, "keep.txt")).To(Equal("keep\n"))
			Expect(fileExists(fresh, "gone.txt")).To(BeFalse())
			Expect(readBytes(fresh, "feature.bin")).To(Equal([]byte{0, 1, 2, 3, 4}))
			if strategy != "ff" {
				Expect(readText(fresh, "main.txt")).To(Equal("main\n"))
			}
			assertAllMainCommitsHaveFiles(orgSlug, project, fresh)
		})
	}
})
