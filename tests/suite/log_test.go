package suite_test

import (
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("nipa log", func() {
	It("shows the history newest first", func() {
		project := newProject("log-order")
		seedRepo(orgSlug, project, map[string][]byte{"a.txt": []byte("a\n")}, "first commit")
		seedRepo(orgSlug, project, map[string][]byte{"b.txt": []byte("b\n")}, "second commit")
		parent := workspace()
		dir := cloneRepo(parent, repoURLFor(orgSlug, project), "work")

		res := runNipa(dir, "log")
		Expect(res.ExitCode).To(Equal(0), res.Output())
		Expect(res.Stdout).To(ContainSubstring("first commit"))
		Expect(res.Stdout).To(ContainSubstring("second commit"))
		Expect(strings.Index(res.Stdout, "second commit")).To(BeNumerically("<", strings.Index(res.Stdout, "first commit")))
	})

	It("limits the number of commits with -n", func() {
		project := newProject("log-limit")
		seedRepo(orgSlug, project, map[string][]byte{"a.txt": []byte("a\n")}, "first commit")
		seedRepo(orgSlug, project, map[string][]byte{"b.txt": []byte("b\n")}, "second commit")
		parent := workspace()
		dir := cloneRepo(parent, repoURLFor(orgSlug, project), "work")

		res := runNipa(dir, "log", "-n", "1")
		Expect(res.ExitCode).To(Equal(0), res.Output())
		Expect(res.Stdout).To(ContainSubstring("second commit"))
		Expect(res.Stdout).NotTo(ContainSubstring("first commit"))
	})

	It("prints one line per commit with --oneline", func() {
		project := newProject("log-oneline")
		seedRepo(orgSlug, project, map[string][]byte{"a.txt": []byte("a\n")}, "first commit")
		seedRepo(orgSlug, project, map[string][]byte{"b.txt": []byte("b\n")}, "second commit")
		parent := workspace()
		dir := cloneRepo(parent, repoURLFor(orgSlug, project), "work")

		res := runNipa(dir, "log", "--oneline")
		Expect(res.ExitCode).To(Equal(0), res.Output())
		Expect(res.Stdout).To(ContainSubstring("second commit"))
		Expect(res.Stdout).NotTo(ContainSubstring("Author:"))

		var out logJSON
		runJSONInto(dir, &out, "log", "--json")
		for _, commit := range out.Commits {
			Expect(res.Stdout).To(ContainSubstring(commit.ID))
		}
	})

	It("returns the history as JSON", func() {
		project := newProject("log-json")
		firstMsg := seedRepo(orgSlug, project, map[string][]byte{"a.txt": []byte("a\n")}, "first commit")
		secondMsg := seedRepo(orgSlug, project, map[string][]byte{"b.txt": []byte("b\n")}, "second commit")
		parent := workspace()
		dir := cloneRepo(parent, repoURLFor(orgSlug, project), "work")

		var out logJSON
		runJSONInto(dir, &out, "log", "--json")
		Expect(out.Commits).To(HaveLen(2))
		Expect(out.Commits[0].Message).To(Equal(secondMsg))
		Expect(out.Commits[1].Message).To(Equal(firstMsg))
		Expect(out.Commits[0].ID).NotTo(BeEmpty())
		Expect(out.Commits[0].Hash).To(HaveLen(64))
		Expect(out.Commits[0].ParentIDs).To(Equal([]string{out.Commits[1].ID}))
		Expect(out.Commits[1].ParentIDs).To(BeEmpty())
		Expect(out.Commits[0].AuthorName).NotTo(BeEmpty())
		Expect(out.Commits[0].CreatedAt).NotTo(BeEmpty())
	})

	It("prints nothing for a project without commits", func() {
		project := newProject("log-empty")
		parent := workspace()
		dir := cloneRepo(parent, repoURLFor(orgSlug, project), "work")

		res := runNipa(dir, "log")
		Expect(res.ExitCode).To(Equal(0), res.Output())
		Expect(res.Stdout).To(BeEmpty())
	})

	It("walks from the pinned commit while detached", func() {
		project := newProject("log-detached")
		firstMsg := seedRepo(orgSlug, project, map[string][]byte{"a.txt": []byte("a\n")}, "first commit")
		url := repoURLFor(orgSlug, project)
		parent := workspace()
		dir := cloneRepo(parent, url, "work")
		Expect(runNipa(dir, "tag", "-c", "v1.0.0").ExitCode).To(Equal(0))

		seedRepo(orgSlug, project, map[string][]byte{"b.txt": []byte("b\n")}, "second commit")
		Expect(runNipa(dir, "switch", "--tag", "v1.0.0").ExitCode).To(Equal(0))

		var out logJSON
		runJSONInto(dir, &out, "log", "--json")
		Expect(out.Commits).To(HaveLen(1))
		Expect(out.Commits[0].Message).To(Equal(firstMsg))
	})

	It("prints plain history with --no-pager and pages only on a terminal", func() {
		project := newProject("log-no-pager")
		message := seedRepo(orgSlug, project, map[string][]byte{"a.txt": []byte("a\n")}, "pager commit")
		dir := cloneRepo(workspace(), repoURLFor(orgSlug, project), "work")

		for _, args := range [][]string{{"log"}, {"log", "--no-pager"}, {"log", "--no-pager", "--oneline"}} {
			piped := runNipaPiped(dir, args...)
			Expect(piped.ExitCode).To(Equal(0), piped.Output())
			Expect(piped.Stdout).To(ContainSubstring(message))
			Expect(piped.Stdout).NotTo(ContainSubstring(ansiEscape), "piped %v output carries ANSI codes", args)
		}

		plain := runNipaPTY(dir, nil, "log", "--no-pager")
		Expect(plain).To(ContainSubstring(message))
		Expect(plain).NotTo(ContainSubstring(ansiEscape), "--no-pager prints without the pager or colors")

		paged := startNipaPTY(dir, nil, "log")
		Eventually(paged.out.String, "20s", "50ms").Should(ContainSubstring(message))
		Expect(paged.out.String()).To(ContainSubstring(ansiEscape), "the interactive pager colors commit ids")
		_, err := paged.master.Write([]byte("q"))
		Expect(err).NotTo(HaveOccurred())
		paged.wait(10 * time.Second)
	})

	Describe("on a history longer than the default limit", Ordered, func() {
		const total = 105
		var (
			dir      string
			messages []string
		)
		hint := "use -n <count> or --all to see more"
		onelineCount := func(out string) int {
			return strings.Count(out, "\n")
		}

		BeforeAll(func() {
			project := newProject("log-default-limit")
			messages = seedHistory(orgSlug, project, "history", total)
			dir = cloneRepo(workspace(), repoURLFor(orgSlug, project), "work")
		})

		It("shows the latest 100 commits and hints at more on stderr only", func() {
			res := runNipa(dir, "log", "--oneline")
			Expect(res.ExitCode).To(Equal(0), res.Output())
			Expect(onelineCount(res.Stdout)).To(Equal(100))
			Expect(res.Stdout).To(ContainSubstring(messages[total-1] + "\n"))
			Expect(res.Stdout).NotTo(ContainSubstring(messages[4] + "\n"))
			Expect(res.Stdout).NotTo(ContainSubstring(hint), "piped stdout stays clean")
			Expect(res.Stderr).To(ContainSubstring("Showing the latest 100 commits"))
			Expect(res.Stderr).To(ContainSubstring(hint))

			var out logJSON
			jsonRes := runJSONInto(dir, &out, "log", "--json")
			Expect(out.Commits).To(HaveLen(100))
			Expect(jsonRes.Stderr).To(ContainSubstring(hint))
		})

		It("shows the full history with --all or -n 0, without a hint", func() {
			for _, args := range [][]string{{"--all"}, {"-n", "0"}} {
				res := runNipa(dir, append([]string{"log", "--oneline"}, args...)...)
				Expect(res.ExitCode).To(Equal(0), res.Output())
				Expect(onelineCount(res.Stdout)).To(Equal(total), "%v", args)
				Expect(res.Stdout).To(ContainSubstring(messages[0] + "\n"))
				Expect(res.Stderr).NotTo(ContainSubstring(hint))
			}
			var out logJSON
			runJSONInto(dir, &out, "log", "--json", "--all")
			Expect(out.Commits).To(HaveLen(total))
			for i := 1; i < total; i++ {
				Expect(out.Commits[i-1].ParentIDs).To(Equal([]string{out.Commits[i].ID}), "pages must not overlap")
			}
		})

		It("honours an explicit -n without a hint", func() {
			res := runNipa(dir, "log", "--oneline", "-n", "5")
			Expect(res.ExitCode).To(Equal(0), res.Output())
			Expect(onelineCount(res.Stdout)).To(Equal(5))
			Expect(res.Stderr).NotTo(ContainSubstring(hint))
		})

		It("rejects --all with a positive -n", func() {
			res := runNipa(dir, "log", "--all", "-n", "5")
			Expect(res.ExitCode).NotTo(Equal(0))
			Expect(res.Output()).To(ContainSubstring("--all cannot be combined"))
		})

		It("ends the pager with the hint when the default limit cut the history", func() {
			paged := startNipaPTY(dir, nil, "log", "--oneline")
			Eventually(paged.out.String, "20s", "50ms").Should(ContainSubstring(messages[total-1]))
			_, err := paged.master.Write([]byte("G"))
			Expect(err).NotTo(HaveOccurred())
			Eventually(paged.out.String, "20s", "50ms").Should(ContainSubstring(hint))
			_, err = paged.master.Write([]byte("q"))
			Expect(err).NotTo(HaveOccurred())
			paged.wait(10 * time.Second)
		})
	})
})
