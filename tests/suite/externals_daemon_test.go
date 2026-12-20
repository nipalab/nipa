package suite_test

import (
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/nipalab/nipa/internal/client/grpc/daemonpb"
)

func externalsByPath(list []*daemonpb.ExternalInfo) map[string]*daemonpb.ExternalInfo {
	out := map[string]*daemonpb.ExternalInfo{}
	for _, e := range list {
		out[e.GetPath()] = e
	}
	return out
}

var _ = Describe("externals over nipa serve and nipa mcp", func() {
	It("lists, syncs and pins externals and runs the externals step after update", func() {
		engine := newProject("dext-engine")
		seedRepo(orgSlug, engine, map[string][]byte{"engine.txt": []byte("engine v1\n")}, "seed engine")
		parentProject := newProject("dext-parent")
		seedRepo(orgSlug, parentProject, map[string][]byte{"README.md": []byte("game\n")}, "seed parent")
		url := repoURLFor(orgSlug, parentProject)

		ws := workspace()
		a := cloneRepo(ws, url, "a")
		add := runNipa(a, "externals", "add", "third_party/engine", "../"+engine)
		Expect(add.ExitCode).To(Equal(0), add.Output())
		Expect(pushRepo(a, "add engine").ExitCode).To(Equal(0))

		b := cloneRepo(ws, url, "b", "--no-externals")
		Expect(fileExists(b, "third_party/engine")).To(BeFalse())

		d := startDaemon()
		d.watch(b)

		list, err := d.client.ListExternals(d.ctx, &daemonpb.ListExternalsRequest{Root: b})
		Expect(err).NotTo(HaveOccurred())
		Expect(list.GetExternals()).To(HaveLen(1))
		ext := list.GetExternals()[0]
		Expect(ext.GetPath()).To(Equal("third_party/engine"))
		Expect(ext.GetState()).To(Equal("missing"))
		Expect(ext.GetPin()).To(HavePrefix("commit "))
		Expect(externalsByPath(d.status(b).GetExternals())).To(HaveKey("third_party/engine"))

		// Mode none is refused; a sync clones the missing external.
		stream, err := d.client.SyncExternals(d.ctx, &daemonpb.SyncExternalsRequest{Root: b, Mode: "none"})
		Expect(err).NotTo(HaveOccurred())
		Expect(opFailure(collectOpEvents(stream)).GetCode()).To(BeEquivalentTo(400))

		stream, err = d.client.SyncExternals(d.ctx, &daemonpb.SyncExternalsRequest{Root: b})
		Expect(err).NotTo(HaveOccurred())
		events := collectOpEvents(stream)
		Expect(opFailure(events)).To(BeNil())
		var reported []string
		for _, ev := range events {
			if e := ev.GetExternal(); e != nil {
				reported = append(reported, e.GetPath()+": "+e.GetAction())
			}
		}
		Expect(reported).To(Equal([]string{"third_party/engine: cloned"}))
		outcome := opResult(events).GetExternals()
		Expect(outcome.GetFailed()).To(BeZero())
		Expect(outcome.GetResults()).To(HaveLen(1))
		Expect(readText(b, "third_party/engine/engine.txt")).To(Equal("engine v1\n"))
		Expect(d.status(b).GetExternals()).To(BeEmpty(), "every external is ok now")

		list, err = d.client.ListExternals(d.ctx, &daemonpb.ListExternalsRequest{Root: b, Status: true})
		Expect(err).NotTo(HaveOccurred())
		Expect(list.GetExternals()[0].GetState()).To(Equal("ok"))
		Expect(list.GetExternals()[0].GetCheckedOut()).NotTo(BeEmpty())

		// A new pin pushed from a: the daemon's update brings the external along.
		nested := filepath.Join(a, "third_party/engine")
		Expect(runNipa(nested, "switch", "main").ExitCode).To(Equal(0))
		pushChange(nested, "engine.txt", "engine v2\n")
		Expect(runNipa(a, "externals", "pin").ExitCode).To(Equal(0))
		Expect(pushRepo(a, "bump engine").ExitCode).To(Equal(0))

		up, err := d.client.Update(d.ctx, &daemonpb.UpdateRequest{Root: b})
		Expect(err).NotTo(HaveOccurred())
		events = collectOpEvents(up)
		Expect(opFailure(events)).To(BeNil())
		sync := opResult(events).GetSync()
		Expect(sync.GetExternals().GetResults()).To(HaveLen(1))
		Expect(sync.GetExternals().GetResults()[0].GetAction()).To(Equal("switched"))
		Expect(readText(b, "third_party/engine/engine.txt")).To(Equal("engine v2\n"))

		// Pin current: the copy is at its pin already.
		pinned, err := d.client.PinExternals(d.ctx, &daemonpb.PinExternalsRequest{Root: b, Paths: []string{"third_party/engine"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(pinned.GetFailed()).To(BeZero())
		Expect(pinned.GetResults()[0].GetAction()).To(Equal("already pinned"))

		// The nested copy is a repository of its own for the daemon.
		info := d.watch(filepath.Join(b, "third_party/engine", "engine.txt"))
		Expect(info.GetRoot()).To(Equal(filepath.Join(b, "third_party/engine")))
		Expect(d.status(info.GetRoot()).GetHead().GetKind()).To(Equal("commit"))
	})

	It("lists externals and switches to a commit over MCP", func() {
		lib := newProject("mext-lib")
		seedRepo(orgSlug, lib, map[string][]byte{"lib.h": []byte("lib\n")}, "seed lib")
		parentProject := newProject("mext-parent")
		seedRepo(orgSlug, parentProject, map[string][]byte{"README.md": []byte("game\n")}, "seed parent")
		ws := workspace()
		dir := cloneRepo(ws, repoURLFor(orgSlug, parentProject), "work")
		first := headCommitOf(dir)
		add := runNipa(dir, "externals", "add", "vendor/lib", "../"+lib)
		Expect(add.ExitCode).To(Equal(0), add.Output())
		Expect(pushRepo(dir, "add lib").ExitCode).To(Equal(0))

		m := startMCP(dir, true)
		var list externalsListJSON
		m.callTool("nipa_externals", map[string]any{"repo": dir}).decode(&list)
		Expect(list.Externals).To(HaveLen(1))
		Expect(list.Externals[0].Path).To(Equal("vendor/lib"))
		Expect(list.Externals[0].State).To(Equal("ok"))

		var head struct {
			Detached string `json:"detached"`
			CommitID string `json:"commit_id"`
		}
		m.callTool("nipa_switch", map[string]any{"repo": dir, "commit": first}).decode(&head)
		Expect(head.Detached).To(Equal("commit"))
		Expect(head.CommitID).To(Equal(first))
	})
})
