package suite_test

import (
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("nipa init", func() {
	It("adopts a folder into an empty project, then add and push make the first commit", func() {
		project := newProject("init-empty")
		dir := filepath.Join(workspace(), "existing")
		writeText(dir, "README.md", "hello from an existing folder\n")
		writeText(dir, "src/main.go", "package main\n")
		writeBytes(dir, "assets/blob.bin", randomBytes(64*1024))

		res := runNipa(dir, "init", repoURLFor(orgSlug, project))
		Expect(res.ExitCode).To(Equal(0), res.Output())
		Expect(res.Output()).To(ContainSubstring("Initialized a nipa working copy"))
		cfg := loadRepoConfig(dir)
		Expect(cfg.URL).To(Equal(repoURLFor(orgSlug, project)))
		Expect(cfg.Branch).To(Equal("main"))

		var st statusJSON
		runJSONInto(dir, &st, "status", "--json")
		Expect(st.Untracked).To(ConsistOf("README.md", "src/main.go", "assets/blob.bin"))
		Expect(st.Modified).To(BeEmpty())

		Expect(runNipa(dir, "add", ".").ExitCode).To(Equal(0))
		push := pushRepo(dir, "first commit from init")
		Expect(push.ExitCode).To(Equal(0), push.Output())
		assertCleanStatus(dir)

		clone := cloneRepo(workspace(), repoURLFor(orgSlug, project), "fresh")
		Expect(readText(clone, "README.md")).To(Equal("hello from an existing folder\n"))
		Expect(readText(clone, "src/main.go")).To(Equal("package main\n"))
		Expect(readBytes(clone, "assets/blob.bin")).To(Equal(readBytes(dir, "assets/blob.bin")))
	})

	It("merges a folder with a project that has files, never overwriting local ones", func() {
		project := newProject("init-merge")
		seedRepo(orgSlug, project, map[string][]byte{
			"same.txt":        []byte("identical\n"),
			"diff.txt":        []byte("server version\n"),
			"remote-only.txt": []byte("downloaded\n"),
			"dir/nested.txt":  []byte("nested remote\n"),
		}, "seed")

		parent := workspace()
		writeText(parent, "work/same.txt", "identical\n")
		writeText(parent, "work/diff.txt", "my local version\n")
		writeText(parent, "work/local-only.txt", "mine\n")
		writeText(parent, "work/.git/HEAD", "ref: refs/heads/main\n")

		res := runNipa(parent, "init", repoURLFor(orgSlug, project), "work")
		Expect(res.ExitCode).To(Equal(0), res.Output())
		Expect(res.Output()).To(ContainSubstring(`add ".git/" to .nipaignore`))
		dir := filepath.Join(parent, "work")

		Expect(readText(dir, "diff.txt")).To(Equal("my local version\n"))
		Expect(readText(dir, "same.txt")).To(Equal("identical\n"))
		Expect(readText(dir, "local-only.txt")).To(Equal("mine\n"))
		Expect(readText(dir, "remote-only.txt")).To(Equal("downloaded\n"))
		Expect(readText(dir, "dir/nested.txt")).To(Equal("nested remote\n"))

		var st statusJSON
		runJSONInto(dir, &st, "status", "--json")
		Expect(st.Modified).To(ConsistOf("diff.txt"))
		Expect(st.Untracked).To(ConsistOf("local-only.txt", ".git/HEAD"))
		Expect(st.Missing).To(BeEmpty())
	})

	It("refuses a file/folder clash and an existing working copy without writing", func() {
		project := newProject("init-clash")
		seedRepo(orgSlug, project, map[string][]byte{
			"assets/a.txt": []byte("remote below a folder\n"),
			"other.txt":    []byte("would be downloaded\n"),
		}, "seed")

		parent := workspace()
		writeText(parent, "work/assets", "a local file where the server has a folder\n")
		res := runNipa(parent, "init", repoURLFor(orgSlug, project), "work")
		Expect(res.ExitCode).To(Equal(1), res.Output())
		Expect(res.Stderr).To(ContainSubstring(`"assets"`))
		Expect(fileExists(parent, "work/.nipa")).To(BeFalse())
		Expect(fileExists(parent, "work/other.txt")).To(BeFalse())

		dir := cloneRepo(workspace(), repoURLFor(orgSlug, project), "clone")
		again := runNipa(dir, "init", repoURLFor(orgSlug, project))
		Expect(again.ExitCode).To(Equal(1), again.Output())
		Expect(again.Stderr).To(ContainSubstring("already a nipa working copy"))
	})

	It("rejects a URL with a sub-path", func() {
		project := newProject("init-subpath")
		res := runNipa(workspace(), "init", repoURLFor(orgSlug, project)+"/docs")
		Expect(res.ExitCode).To(Equal(1), res.Output())
		Expect(res.Stderr).To(ContainSubstring("sub-path"))
	})
})
