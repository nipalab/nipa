package suite_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// The server-side externals checks (docs/EXTERNALS.md 4.9): they are the
// safety net for clients that do not know the boundary rule, so each case
// takes a path the client-side checks do not see.
var _ = Describe("server-side externals checks", func() {
	const pin = "commit=4fz1k9q2ab optional"

	It("refuses a push into an external from a copy that does not see the declaration", func() {
		parent := newProject("extsrv-push")
		seedRepo(orgSlug, parent, map[string][]byte{
			"README.md":       []byte("game\n"),
			"vendor/keep.txt": []byte("keep\n"),
			".nipaexternals":  []byte("vendor/ext  ../extsrv-missing  " + pin + "\n"),
		}, "declare the external")
		url := repoURLFor(orgSlug, parent)
		ws := workspace()

		// A sparse copy of vendor has no root .nipaexternals on disk, so the
		// client's own boundary declares nothing and the push goes out.
		sparse := cloneRepo(ws, url, "sparse", "--sparse", "vendor")
		Expect(fileExists(sparse, ".nipaexternals")).To(BeFalse())
		writeText(sparse, "vendor/ext/hack.txt", "hack\n")
		Expect(runNipa(sparse, "add", "vendor/ext/hack.txt").ExitCode).To(Equal(0))
		res := pushRepo(sparse, "write into the external")
		Expect(res.ExitCode).NotTo(Equal(0), res.Output())
		Expect(res.Output()).To(ContainSubstring(`path "vendor/ext/hack.txt" is inside external "vendor/ext" declared in .nipaexternals`))

		// A sibling folder with the same prefix is the parent's.
		other := cloneRepo(ws, url, "other", "--sparse", "vendor")
		writeText(other, "vendor/extfoo/ok.txt", "ok\n")
		Expect(runNipa(other, "add", "vendor/extfoo/ok.txt").ExitCode).To(Equal(0))
		res = pushRepo(other, "sibling folder")
		Expect(res.ExitCode).To(Equal(0), res.Output())
	})

	It("refuses a merge request whose clean text merge leaves a malformed .nipaexternals", func() {
		line := func(path, url string) string { return path + "  " + url + "  " + pin }
		base := []string{line("a", "../a"), "# keep", "# these", "# lines", line("z", "../z")}
		join := func(lines ...string) string { return strings.Join(lines, "\n") + "\n" }

		parent := newProject("extsrv-merge")
		seedRepo(orgSlug, parent, map[string][]byte{".nipaexternals": []byte(join(base...))}, "seed externals")
		url := repoURLFor(orgSlug, parent)
		ws := workspace()

		feature := cloneRepo(ws, url, "feature")
		Expect(runNipa(feature, "branch", "-c", "feature").ExitCode).To(Equal(0))
		pushChange(feature, ".nipaexternals", join(base[0], line("dup", "../one"), base[1], base[2], base[3], base[4]))

		main := cloneRepo(ws, url, "main")
		pushChange(main, ".nipaexternals", join(append(append([]string{}, base...), line("dup", "../two"))...))

		res := runNipa(main, "mr", "create", "--title", "Two dups", "--source", "feature", "--target", "main")
		Expect(res.ExitCode).To(Equal(0), res.Output())
		for _, strategy := range []string{"merge", "squash", "rebase"} {
			merge := runNipa(main, "mr", "merge", "1", "--strategy", strategy)
			Expect(merge.ExitCode).NotTo(Equal(0), merge.Output())
			Expect(merge.Output()).To(ContainSubstring(`.nipaexternals:7: duplicate external path "dup"`), strategy)
		}
	})
})
