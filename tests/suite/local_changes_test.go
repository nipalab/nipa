package suite_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("merge and revert with local changes", func() {
	const refusal = "local changes to 1 file(s) would be overwritten"

	// setup leaves main checked out with a feature branch that changed a.txt.
	setup := func(name string) string {
		project := newProject(name)
		seedRepo(orgSlug, project, map[string][]byte{"a.txt": []byte("one\n"), "b.txt": []byte("b\n")}, "seed")
		dir := cloneRepo(workspace(), repoURLFor(orgSlug, project), "work")
		Expect(runNipa(dir, "branch", "-c", "feature").ExitCode).To(Equal(0))
		writeText(dir, "a.txt", "two\n")
		Expect(runNipa(dir, "add", "a.txt").ExitCode).To(Equal(0))
		Expect(pushRepo(dir, "change a").ExitCode).To(Equal(0))
		Expect(runNipa(dir, "switch", "main").ExitCode).To(Equal(0))
		return dir
	}

	for _, noFF := range []bool{false, true} {
		title, name, args := "fast-forward", "dirty-ff", []string{"merge", "feature"}
		if noFF {
			title, name, args = "merge commit", "dirty-noff", []string{"merge", "feature", "--no-ff"}
		}
		It("refuses a "+title+" over a local edit and keeps it", func() {
			dir := setup(name)
			writeText(dir, "a.txt", "mine\n")
			writeText(dir, "b.txt", "unrelated\n")

			res := runNipa(dir, args...)
			Expect(res.ExitCode).To(Equal(1), res.Output())
			Expect(res.Output()).To(ContainSubstring(refusal))
			Expect(res.Output()).NotTo(ContainSubstring("--force"))
			Expect(readText(dir, "a.txt")).To(Equal("mine\n"))

			var log logJSON
			runJSONInto(dir, &log, "log", "--json")
			Expect(log.Commits).To(HaveLen(1), "the server branch did not move")

			Expect(runNipa(dir, "restore", "a.txt").ExitCode).To(Equal(0))
			res = runNipa(dir, args...)
			Expect(res.ExitCode).To(Equal(0), res.Output())
			Expect(readText(dir, "a.txt")).To(Equal("two\n"))
			Expect(readText(dir, "b.txt")).To(Equal("unrelated\n"), "an unrelated edit stays")
		})
	}

	It("refuses a revert over a local edit without leaving it in progress", func() {
		dir := setup("dirty-revert")
		Expect(runNipa(dir, "merge", "feature").ExitCode).To(Equal(0))
		var log logJSON
		runJSONInto(dir, &log, "log", "--json")
		writeText(dir, "a.txt", "mine\n")
		writeText(dir, "b.txt", "unrelated\n")

		res := runNipa(dir, "revert", log.Commits[0].ID)
		Expect(res.ExitCode).To(Equal(1), res.Output())
		Expect(res.Output()).To(ContainSubstring(refusal))
		Expect(readText(dir, "a.txt")).To(Equal("mine\n"))

		Expect(runNipa(dir, "restore", "a.txt").ExitCode).To(Equal(0))
		res = runNipa(dir, "revert", log.Commits[0].ID)
		Expect(res.ExitCode).To(Equal(0), res.Output())
		Expect(readText(dir, "a.txt")).To(Equal("one\n"))
		Expect(readText(dir, "b.txt")).To(Equal("unrelated\n"))
	})
})
