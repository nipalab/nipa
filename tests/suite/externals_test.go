package suite_test

import (
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type externalsListJSON struct {
	Externals []struct {
		Path       string `json:"path"`
		URL        string `json:"url"`
		Pin        string `json:"pin"`
		Commit     string `json:"commit"`
		CheckedOut string `json:"checked_out"`
		State      string `json:"state"`
		Detail     string `json:"detail"`
	} `json:"externals"`
}

func externalStates(dir string) map[string]string {
	GinkgoHelper()
	var out externalsListJSON
	res := runJSONInto(dir, &out, "externals", "list", "--json")
	Expect(res.ExitCode).To(Equal(0), res.Output())
	states := map[string]string{}
	for _, e := range out.Externals {
		states[e.Path] = e.State
	}
	return states
}

// headCommitOf is the checked-out commit id of a working copy.
func headCommitOf(dir string) string {
	GinkgoHelper()
	var out logJSON
	res := runJSONInto(dir, &out, "log", "--json", "-n", "1")
	Expect(res.ExitCode).To(Equal(0), res.Output())
	Expect(out.Commits).NotTo(BeEmpty())
	return out.Commits[0].ID
}

// pushChange edits path in the working copy at dir (on a branch) and pushes.
func pushChange(dir, path, content string) {
	GinkgoHelper()
	writeText(dir, path, content)
	Expect(runNipa(dir, "add", path).ExitCode).To(Equal(0))
	res := pushRepo(dir, "change "+path)
	Expect(res.ExitCode).To(Equal(0), res.Output())
}

// replacePin rewrites the commit= of the line mounted at path.
func replacePin(dir, path, commit string) {
	GinkgoHelper()
	data := readText(dir, ".nipaexternals")
	var lines []string
	for _, line := range strings.Split(data, "\n") {
		if strings.HasPrefix(line, path+" ") {
			fields := strings.Fields(line)
			for i, f := range fields {
				if strings.HasPrefix(f, "commit=") {
					fields[i] = "commit=" + commit
				}
			}
			line = strings.Join(fields, " ")
		}
		lines = append(lines, line)
	}
	writeText(dir, ".nipaexternals", strings.Join(lines, "\n"))
}

var _ = Describe("nipa externals", func() {
	It("clones, pins, updates and forces externals", func() {
		engine := newProject("ext-engine")
		seedRepo(orgSlug, engine, map[string][]byte{"engine.txt": []byte("engine v1\n")}, "seed engine")
		ui := newProject("ext-ui")
		seedRepo(orgSlug, ui, map[string][]byte{"src/button.cs": []byte("button\n"), "docs/ui.md": []byte("ui\n")}, "seed ui")
		parentProject := newProject("ext-parent")
		seedRepo(orgSlug, parentProject, map[string][]byte{"README.md": []byte("game\n")}, "seed parent")
		url := repoURLFor(orgSlug, parentProject)

		ws := workspace()
		a := cloneRepo(ws, url, "a")
		add := runNipa(a, "externals", "add", "third_party/engine", "../"+engine)
		Expect(add.ExitCode).To(Equal(0), add.Output())
		Expect(add.Output()).To(ContainSubstring("external third_party/engine: cloned at"))
		Expect(readText(a, "third_party/engine/engine.txt")).To(Equal("engine v1\n"))
		add = runNipa(a, "externals", "add", "vendor/ui", "/"+orgSlug+"/"+ui, "--root", "src")
		Expect(add.ExitCode).To(Equal(0), add.Output())
		Expect(readText(a, "vendor/ui/button.cs")).To(Equal("button\n"))
		Expect(fileExists(a, "vendor/ui/docs")).To(BeFalse())
		Expect(readText(a, ".nipaexternals")).To(ContainSubstring("vendor/ui /" + orgSlug + "/" + ui))

		var st statusJSON
		runJSONInto(a, &st, "status", "--json")
		Expect(st.Staged).To(Equal([]string{".nipaexternals"}))
		Expect(st.Untracked).To(BeEmpty(), "the nested copies are boundaries")
		Expect(pushRepo(a, "add externals").ExitCode).To(Equal(0))
		Expect(externalStates(a)).To(Equal(map[string]string{"third_party/engine": "ok", "vendor/ui": "ok"}))

		// A second working copy gets the externals on clone.
		b := cloneRepo(ws, url, "b")
		Expect(readText(b, "third_party/engine/engine.txt")).To(Equal("engine v1\n"))
		Expect(readText(b, "vendor/ui/button.cs")).To(Equal("button\n"))
		Expect(loadRepoConfig(filepath.Join(b, "third_party/engine")).Head.Kind).To(Equal("commit"))
		assertCleanStatus(b)

		// Work inside the external, then record the new pin in the parent.
		nested := filepath.Join(a, "third_party/engine")
		Expect(runNipa(nested, "switch", "main").ExitCode).To(Equal(0))
		pushChange(nested, "engine.txt", "engine v2\n")
		Expect(externalStates(a)["third_party/engine"]).To(Equal("moved"))
		pin := runNipa(a, "externals", "pin", "third_party/engine")
		Expect(pin.ExitCode).To(Equal(0), pin.Output())
		Expect(pin.Output()).To(ContainSubstring("external third_party/engine: pinned to " + headCommitOf(nested)))
		Expect(pushRepo(a, "bump engine").ExitCode).To(Equal(0))

		up := runNipa(b, "update")
		Expect(up.ExitCode).To(Equal(0), up.Output())
		Expect(up.Output()).To(ContainSubstring("external third_party/engine: switched to"))
		Expect(up.Output()).To(ContainSubstring("external vendor/ui: up to date"))
		Expect(readText(b, "third_party/engine/engine.txt")).To(Equal("engine v2\n"))

		// Up to date parent: the externals check stays local.
		again := runNipa(b, "update")
		Expect(again.ExitCode).To(Equal(0), again.Output())
		Expect(again.Output()).To(ContainSubstring("Already up to date."))
		Expect(again.Output()).To(ContainSubstring("external third_party/engine: up to date"))

		// Local changes in the external are refused like a normal update.
		writeText(b, "third_party/engine/engine.txt", "local edit\n")
		pushChange(nested, "engine.txt", "engine v3\n")
		Expect(runNipa(a, "externals", "pin").ExitCode).To(Equal(0))
		Expect(pushRepo(a, "bump engine again").ExitCode).To(Equal(0))
		refused := runNipa(b, "update")
		Expect(refused.ExitCode).To(Equal(1), refused.Output())
		Expect(refused.Output()).To(ContainSubstring("external third_party/engine: error"))
		Expect(refused.Stderr).To(ContainSubstring("1 external not synced: third_party/engine"))
		Expect(readText(b, "third_party/engine/engine.txt")).To(Equal("local edit\n"))
		Expect(readText(b, ".nipaexternals")).To(Equal(readText(a, ".nipaexternals")), "the parent update itself succeeded")
		Expect(externalStates(b)["third_party/engine"]).To(Equal("out of date"))
		forced := runNipa(b, "update", "--force")
		Expect(forced.ExitCode).To(Equal(0), forced.Output())
		Expect(readText(b, "third_party/engine/engine.txt")).To(Equal("engine v3\n"))

		// Hand-edited garbage is refused before the upload.
		writeText(a, ".nipaexternals", "broken\n")
		Expect(runNipa(a, "add", ".nipaexternals").ExitCode).To(Equal(0))
		bad := pushRepo(a, "broken externals")
		Expect(bad.ExitCode).NotTo(Equal(0))
		Expect(bad.Output()).To(ContainSubstring("cannot push: .nipaexternals"))
	})

	It("skips optional externals unless asked, and warns on tags of unpinned ones", func() {
		art := newProject("ext-art")
		seedRepo(orgSlug, art, map[string][]byte{"tex.png": []byte("png\n")}, "seed art")
		lib := newProject("ext-lib")
		seedRepo(orgSlug, lib, map[string][]byte{"lib.h": []byte("lib\n")}, "seed lib")
		parentProject := newProject("ext-opt-parent")
		seedRepo(orgSlug, parentProject, map[string][]byte{"README.md": []byte("x\n")}, "seed parent")
		url := repoURLFor(orgSlug, parentProject)
		ws := workspace()
		a := cloneRepo(ws, url, "a")
		Expect(runNipa(a, "externals", "add", "art", "../"+art, "--optional").ExitCode).To(Equal(0))
		Expect(runNipa(a, "externals", "add", "lib", "../"+lib, "--float").ExitCode).To(Equal(0))
		Expect(pushRepo(a, "externals").ExitCode).To(Equal(0))

		res := runNipa(ws, "clone", url, "b")
		Expect(res.ExitCode).To(Equal(0), res.Output())
		b := filepath.Join(ws, "b")
		Expect(res.Output()).To(ContainSubstring("external art: skipped (optional)"))
		Expect(fileExists(b, "art")).To(BeFalse())
		Expect(readText(b, "lib/lib.h")).To(Equal("lib\n"))
		status := runNipa(b, "status")
		Expect(status.Output()).To(ContainSubstring("Externals:"))
		Expect(status.Output()).To(ContainSubstring("art: optional"))
		Expect(status.Output()).To(ContainSubstring("lib: not pinned"))

		all := runNipa(b, "externals", "sync", "--externals=all")
		Expect(all.ExitCode).To(Equal(0), all.Output())
		Expect(readText(b, "art/tex.png")).To(Equal("png\n"))

		// A floating external follows its branch on update.
		libDir := cloneRepo(ws, repoURLFor(orgSlug, lib), "lib-work")
		pushChange(libDir, "lib.h", "lib v2\n")
		up := runNipa(b, "update")
		Expect(up.ExitCode).To(Equal(0), up.Output())
		Expect(readText(b, "lib/lib.h")).To(Equal("lib v2\n"))

		none := runNipa(ws, "clone", url, "c", "--no-externals")
		Expect(none.ExitCode).To(Equal(0), none.Output())
		Expect(fileExists(filepath.Join(ws, "c"), "lib")).To(BeFalse())

		tag := runNipa(a, "tag", "-c", "v1")
		Expect(tag.ExitCode).To(Equal(0), tag.Output())
		Expect(tag.Stderr).To(ContainSubstring("1 external is not pinned; the tag will not reproduce them (lib)"))
	})

	It("keeps the parent when an external is not readable and reports it", func() {
		secret := newProject("ext-secret")
		seedRepo(orgSlug, secret, map[string][]byte{"s.txt": []byte("s\n")}, "seed secret")
		parentProject := newProject("ext-acl-parent")
		seedRepo(orgSlug, parentProject, map[string][]byte{"README.md": []byte("x\n")}, "seed parent")
		url := repoURLFor(orgSlug, parentProject)
		ws := workspace()
		a := cloneRepo(ws, url, "a")
		Expect(runNipa(a, "externals", "add", "secret", "../"+secret).ExitCode).To(Equal(0))
		Expect(pushRepo(a, "externals").ExitCode).To(Equal(0))

		reader := newIdentity("ext-reader")
		Expect(runNipa(a, "acl", "grant", "--user", reader.userID, "--permission", "read").ExitCode).To(Equal(0))
		res := runNipaAs(reader, ws, "clone", url, "r")
		Expect(res.ExitCode).To(Equal(1), res.Output())
		r := filepath.Join(ws, "r")
		Expect(readText(r, "README.md")).To(Equal("x\n"))
		Expect(fileExists(r, "secret/s.txt")).To(BeFalse())
		Expect(res.Stderr).To(ContainSubstring("1 external not synced: secret"))

		var out externalsListJSON
		runJSONIntoAs(reader, r, &out, "externals", "list", "--json")
		Expect(out.Externals).To(HaveLen(1))
		Expect(out.Externals[0].State).To(Equal("no access"))
	})

	It("removes clean externals and keeps dirty ones", func() {
		one := newProject("ext-one")
		seedRepo(orgSlug, one, map[string][]byte{"one.txt": []byte("1\n")}, "seed one")
		two := newProject("ext-two")
		seedRepo(orgSlug, two, map[string][]byte{"two.txt": []byte("2\n")}, "seed two")
		parentProject := newProject("ext-rm-parent")
		seedRepo(orgSlug, parentProject, map[string][]byte{"README.md": []byte("x\n")}, "seed parent")
		url := repoURLFor(orgSlug, parentProject)
		ws := workspace()
		a := cloneRepo(ws, url, "a")
		Expect(runNipa(a, "externals", "add", "one", "../"+one).ExitCode).To(Equal(0))
		Expect(runNipa(a, "externals", "add", "two", "../"+two).ExitCode).To(Equal(0))
		Expect(pushRepo(a, "externals").ExitCode).To(Equal(0))
		b := cloneRepo(ws, url, "b")
		writeText(b, "two/two.txt", "dirty\n")

		rm := runNipa(a, "externals", "remove", "one")
		Expect(rm.ExitCode).To(Equal(0), rm.Output())
		Expect(rm.Output()).To(ContainSubstring("external one: removed"))
		Expect(fileExists(a, "one")).To(BeFalse())
		Expect(runNipa(a, "externals", "remove", "two").ExitCode).To(Equal(0))
		Expect(pushRepo(a, "drop externals").ExitCode).To(Equal(0))

		up := runNipa(b, "update")
		Expect(up.ExitCode).To(Equal(0), up.Output())
		Expect(up.Output()).To(ContainSubstring("external one: removed"))
		Expect(up.Output()).To(ContainSubstring("external two: kept"))
		Expect(fileExists(b, "one")).To(BeFalse())
		Expect(readText(b, "two/two.txt")).To(Equal("dirty\n"))
		Expect(fileExists(b, "two/.nipa/config")).To(BeTrue())
		var st statusJSON
		runJSONInto(b, &st, "status", "--json")
		Expect(st.Untracked).To(BeEmpty(), "the kept copy stays a boundary")
	})

	It("merges independent bumps cleanly and conflicts on the same external", func() {
		one := newProject("ext-m-one")
		seedRepo(orgSlug, one, map[string][]byte{"one.txt": []byte("1\n")}, "seed one")
		two := newProject("ext-m-two")
		seedRepo(orgSlug, two, map[string][]byte{"two.txt": []byte("2\n")}, "seed two")
		parentProject := newProject("ext-m-parent")
		seedRepo(orgSlug, parentProject, map[string][]byte{"README.md": []byte("x\n")}, "seed parent")
		url := repoURLFor(orgSlug, parentProject)
		ws := workspace()
		a := cloneRepo(ws, url, "a")
		Expect(runNipa(a, "externals", "add", "one", "../"+one).ExitCode).To(Equal(0))
		Expect(runNipa(a, "externals", "add", "two", "../"+two).ExitCode).To(Equal(0))
		Expect(pushRepo(a, "externals").ExitCode).To(Equal(0))

		oneWork := cloneRepo(ws, repoURLFor(orgSlug, one), "one-work")
		var oneCommits []string
		for _, v := range []string{"v2", "v3", "v4"} {
			pushChange(oneWork, "one.txt", "1 "+v+"\n")
			oneCommits = append(oneCommits, headCommitOf(oneWork))
		}
		twoWork := cloneRepo(ws, repoURLFor(orgSlug, two), "two-work")
		pushChange(twoWork, "two.txt", "2 v2\n")
		twoV2 := headCommitOf(twoWork)

		bump := func(branch, path, commit string) {
			GinkgoHelper()
			Expect(runNipa(a, "switch", branch, "--no-externals").ExitCode).To(Equal(0))
			replacePin(a, path, commit)
			Expect(runNipa(a, "add", ".nipaexternals").ExitCode).To(Equal(0))
			res := pushRepo(a, branch+" bumps "+path)
			Expect(res.ExitCode).To(Equal(0), res.Output())
		}
		Expect(runNipa(a, "branch", "-c", "feature").ExitCode).To(Equal(0))
		bump("feature", "one", oneCommits[0])
		bump("main", "two", twoV2)
		merge := runNipa(a, "merge", "-m", uniqueMessage("merge feature"), "feature")
		Expect(merge.ExitCode).To(Equal(0), merge.Output())
		file := readText(a, ".nipaexternals")
		Expect(file).To(ContainSubstring("commit=" + oneCommits[0]))
		Expect(file).To(ContainSubstring("commit=" + twoV2))
		sync := runNipa(a, "externals", "sync")
		Expect(sync.ExitCode).To(Equal(0), sync.Output())
		Expect(readText(a, "one/one.txt")).To(Equal("1 v2\n"))
		Expect(readText(a, "two/two.txt")).To(Equal("2 v2\n"))

		// Both sides bump the same external: a plain text conflict.
		bump("feature", "one", oneCommits[1])
		bump("main", "one", oneCommits[2])
		conflict := runNipa(a, "merge", "-m", uniqueMessage("merge feature again"), "feature")
		Expect(conflict.ExitCode).NotTo(Equal(0), conflict.Output())
		Expect(conflict.Output()).To(ContainSubstring(".nipaexternals"))
		Expect(readText(a, ".nipaexternals")).To(ContainSubstring("<<<<<<<"))
		broken := runNipa(a, "externals", "sync")
		Expect(broken.ExitCode).To(Equal(1), broken.Output())
		Expect(broken.Output()).To(ContainSubstring("resolve the conflict"))
	})
})
