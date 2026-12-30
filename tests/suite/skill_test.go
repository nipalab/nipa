package suite_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("nipa skill", func() {
	It("installs the skill into a working copy and shares it through a push", func() {
		project := newProject("skill")
		seedRepo(orgSlug, project, map[string][]byte{"AGENTS.md": []byte("# Rules\n")}, "seed")
		url := repoURLFor(orgSlug, project)
		parent := workspace()
		dir := cloneRepo(parent, url, "work")

		res := runNipa(dir, "skill", "install", "--agents-md")
		Expect(res.ExitCode).To(Equal(0), res.Output())
		Expect(res.Stdout).To(ContainSubstring("nipa add .claude/skills/nipa .agents/skills/nipa AGENTS.md"))

		add := runNipa(dir, "add", ".claude/skills/nipa", ".agents/skills/nipa", "AGENTS.md")
		Expect(add.ExitCode).To(Equal(0), add.Output())
		push := pushRepo(dir, "add the nipa skill")
		Expect(push.ExitCode).To(Equal(0), push.Output())

		other := cloneRepo(parent, url, "other")
		show := runNipa(other, "skill", "show")
		Expect(show.ExitCode).To(Equal(0), show.Output())
		Expect(readText(other, ".claude/skills/nipa/SKILL.md")).To(Equal(show.Stdout))
		Expect(readText(other, "AGENTS.md")).To(HavePrefix("# Rules\n\n<!-- nipa:begin -->"))

		again := runNipa(other, "skill", "install", "--agents-md")
		Expect(again.ExitCode).To(Equal(0), again.Output())
		Expect(again.Stdout).NotTo(ContainSubstring("nipa add"), "a teammate's copy is up to date")
		assertCleanStatus(other)
	})

	It("installs for the user with --global and refuses outside a working copy without it", func() {
		home := workspace()
		env := []string{"HOME=" + home, "USERPROFILE=" + home}

		res := runNipaEnv(workspace(), env, "skill", "install")
		Expect(res.ExitCode).To(Equal(1), res.Output())
		Expect(res.Output()).To(ContainSubstring("--global"))

		res = runNipaEnv(workspace(), env, "skill", "install", "--global", "--agent", "codex")
		Expect(res.ExitCode).To(Equal(0), res.Output())
		Expect(fileExists(home, ".agents/skills/nipa/SKILL.md")).To(BeTrue())
		Expect(fileExists(home, ".claude")).To(BeFalse())
	})
})
