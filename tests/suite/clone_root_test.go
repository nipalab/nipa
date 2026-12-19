package suite_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("nipa clone --root", func() {
	It("checks out one project folder as the working copy root", func() {
		project := newProject("clone-root")
		seedRepo(orgSlug, project, map[string][]byte{
			"src/solver.cpp": []byte("int solve();\n"),
			"src/lib/a.h":    []byte("#pragma once\n"),
			"docs/guide.md":  []byte("# guide\n"),
			"README.md":      []byte("readme\n"),
		}, "seed")
		url := repoURLFor(orgSlug, project)
		parent := workspace()

		dir := cloneRepo(parent, url, "rooted", "--root", "src")
		Expect(readText(dir, "solver.cpp")).To(Equal("int solve();\n"))
		Expect(readText(dir, "lib/a.h")).To(Equal("#pragma once\n"))
		Expect(fileExists(dir, "src")).To(BeFalse())
		Expect(fileExists(dir, "docs/guide.md")).To(BeFalse())
		Expect(fileExists(dir, "README.md")).To(BeFalse())
		cfg := loadRepoConfig(dir)
		Expect(cfg.Root).To(Equal("src"))
		assertCleanStatus(dir)

		res := runNipa(dir, "status")
		Expect(res.ExitCode).To(Equal(0), res.Output())
		Expect(res.Output()).To(ContainSubstring("Root: src/"))

		// Edit, add and push with paths relative to the root.
		writeText(dir, "solver.cpp", "int solve() { return 42; }\n")
		writeText(dir, "lib/b.h", "#pragma once // b\n")
		var st statusJSON
		runJSONInto(dir, &st, "status", "--json")
		Expect(st.Root).To(Equal("src"))
		Expect(st.Modified).To(Equal([]string{"solver.cpp"}))
		Expect(st.Untracked).To(Equal([]string{"lib/b.h"}))
		Expect(runNipa(dir, "add", "solver.cpp", "lib").ExitCode).To(Equal(0))
		push := pushRepo(dir, "rooted edit")
		Expect(push.ExitCode).To(Equal(0), push.Output())
		assertCleanStatus(dir)

		// A clone of the whole project sees the push under src/.
		full := cloneRepo(parent, url, "full")
		Expect(readText(full, "src/solver.cpp")).To(Equal("int solve() { return 42; }\n"))
		Expect(readText(full, "src/lib/b.h")).To(Equal("#pragma once // b\n"))
		Expect(readText(full, "docs/guide.md")).To(Equal("# guide\n"))

		// A change from the full clone reaches the rooted one by update.
		writeText(full, "src/solver.cpp", "int solve() { return 7; }\n")
		writeText(full, "docs/guide.md", "# guide v2\n")
		Expect(runNipa(full, "add", "src/solver.cpp", "docs/guide.md").ExitCode).To(Equal(0))
		Expect(pushRepo(full, "full edit").ExitCode).To(Equal(0))
		up := runNipa(dir, "update")
		Expect(up.ExitCode).To(Equal(0), up.Output())
		Expect(readText(dir, "solver.cpp")).To(Equal("int solve() { return 7; }\n"))
		Expect(fileExists(dir, "docs")).To(BeFalse())
		assertCleanStatus(dir)
	})

	It("keeps sparse prefixes relative to the root", func() {
		project := newProject("clone-root-sparse")
		seedRepo(orgSlug, project, map[string][]byte{
			"src/lib/a.h":   []byte("a\n"),
			"src/tools/t.c": []byte("t\n"),
			"docs/x.md":     []byte("x\n"),
		}, "seed")
		dir := cloneRepo(workspace(), repoURLFor(orgSlug, project), "rooted", "--root", "src", "--sparse", "lib")
		Expect(readText(dir, "lib/a.h")).To(Equal("a\n"))
		Expect(fileExists(dir, "tools/t.c")).To(BeFalse())

		res := runNipa(dir, "sparse-checkout", "list")
		Expect(res.ExitCode).To(Equal(0), res.Output())
		Expect(res.Output()).To(ContainSubstring("root: src/"))
		Expect(res.Output()).To(ContainSubstring("lib"))

		add := runNipa(dir, "sparse-checkout", "add", "tools")
		Expect(add.ExitCode).To(Equal(0), add.Output())
		Expect(readText(dir, "tools/t.c")).To(Equal("t\n"))
		Expect(loadRepoConfig(dir).Sparse).To(Equal([]string{"src/lib", "src/tools"}))

		disable := runNipa(dir, "sparse-checkout", "disable")
		Expect(disable.ExitCode).To(Equal(0), disable.Output())
		Expect(fileExists(dir, "docs")).To(BeFalse(), "disabling sparse checks out the whole root, not the project")
		assertCleanStatus(dir)
	})

	It("refuses merge and revert, and a URL path with --root", func() {
		project := newProject("clone-root-refuse")
		seedRepo(orgSlug, project, map[string][]byte{"src/a.txt": []byte("a\n")}, "seed")
		url := repoURLFor(orgSlug, project)
		parent := workspace()
		dir := cloneRepo(parent, url, "rooted", "--root", "src")

		merge := runNipa(dir, "merge", "main")
		Expect(merge.ExitCode).NotTo(Equal(0))
		Expect(merge.Output()).To(ContainSubstring(`re-rooted clone (root "src/")`))
		revert := runNipa(dir, "revert", "HEAD")
		Expect(revert.ExitCode).NotTo(Equal(0))
		Expect(revert.Output()).To(ContainSubstring(`re-rooted clone (root "src/")`))

		res := runNipa(parent, "clone", "--root", "src", url+"/src", "bad")
		Expect(res.ExitCode).NotTo(Equal(0))
		Expect(res.Output()).To(ContainSubstring("--root cannot be combined with a path in the URL"))
	})
})
