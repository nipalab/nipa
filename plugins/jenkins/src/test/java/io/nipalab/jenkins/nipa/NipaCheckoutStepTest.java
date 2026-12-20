package io.nipalab.jenkins.nipa;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import hudson.AbortException;
import hudson.EnvVars;
import hudson.FilePath;
import hudson.Functions;
import hudson.model.Result;
import hudson.tools.ToolProperty;
import java.io.File;
import java.nio.file.Files;
import java.util.List;
import org.jenkinsci.plugins.workflow.cps.CpsFlowDefinition;
import org.jenkinsci.plugins.workflow.job.WorkflowJob;
import org.jenkinsci.plugins.workflow.job.WorkflowRun;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.jvnet.hudson.test.JenkinsRule;
import org.jvnet.hudson.test.junit.jupiter.WithJenkins;

@WithJenkins
class NipaCheckoutStepTest {
    private static final String URL = "https://nipa.example.com/acme/game";
    private static final String EVENT_ENV =
            "'NIPA_SERVER=nipa','NIPA_ORG=acme','NIPA_PROJECT=game'";

    private JenkinsRule j;
    private FakeCli cli;

    @BeforeEach
    void setUp(JenkinsRule rule) throws Exception {
        assumeTrue(!Functions.isWindows(), "the fake nipa CLI is a shell script");
        j = rule;
        TestSupport.configureServer("https://nipa.example.com");
        cli = new FakeCli(j.jenkins.getRootDir());
        installation("fake", cli.dir.toString());
    }

    private static void installation(String name, String home) {
        NipaInstallation.DescriptorImpl d = jenkinsDescriptor();
        d.setInstallations(new NipaInstallation(name, home, List.<ToolProperty<?>>of()));
    }

    private static NipaInstallation.DescriptorImpl jenkinsDescriptor() {
        return jenkins.model.Jenkins.get().getDescriptorByType(NipaInstallation.DescriptorImpl.class);
    }

    private WorkflowJob job(String script) throws Exception {
        WorkflowJob p = j.createProject(WorkflowJob.class);
        p.setDefinition(new CpsFlowDefinition(script, true));
        return p;
    }

    private WorkflowRun build(WorkflowJob p, String script, Result expected) throws Exception {
        p.setDefinition(new CpsFlowDefinition(script, true));
        return j.assertBuildStatus(expected, p.scheduleBuild2(0));
    }

    private WorkflowRun run(String script, Result expected) throws Exception {
        return j.assertBuildStatus(expected, job(script).scheduleBuild2(0));
    }

    private static String withEnv(String vars, String body) {
        return "node { withEnv([" + vars + "]) { " + body + " } }";
    }

    @Test
    void clonesTheEventBranchPinnedToTheHeadCommit() throws Exception {
        WorkflowJob p = job("");
        WorkflowRun r = build(p, withEnv(EVENT_ENV + ",'NIPA_BRANCH=feature/x','NIPA_HEAD_COMMIT=c42'",
                "def co = nipaCheckout(sparse: 'assets, src')\n"
                        + "echo \"result dir=${co.dir} branch=${co.branch} commit=${co.commit} tag=${co.tag}\"\n"
                        + "echo \"env commit=${env.NIPA_CHECKOUT_COMMIT}\"\n"
                        + "sh 'echo sh branch=$NIPA_CHECKOUT_BRANCH; test -f marker.txt'"), Result.SUCCESS);
        assertEquals(List.of(
                "clone -b feature/x --sparse assets,src " + URL + " .",
                "switch --force --commit c42"), cli.calls());
        String raw = cli.rawLog();
        assertTrue(raw.contains("token=set"), raw);
        assertFalse(raw.contains("token=unset"), raw);
        assertFalse(raw.contains(TestSupport.TOKEN), "the token is never on the command line: " + raw);
        j.assertLogContains("fake nipa sees token " + MaskingOutputStream.MASK, r);
        j.assertLogNotContains(TestSupport.TOKEN, r);
        FilePath ws = j.jenkins.getWorkspaceFor(p);
        j.assertLogContains("result dir=" + ws.getRemote() + " branch=feature/x commit=c42 tag=", r);
        j.assertLogContains("env commit=c42", r);
        j.assertLogContains("sh branch=feature/x", r);
        j.assertLogContains("checked out branch feature/x at commit c42", r);
        assertTrue(raw.contains("pwd=" + new File(ws.getRemote()).getCanonicalPath())
                || raw.contains("pwd=" + ws.getRemote()), raw);
        NipaCheckoutAction a = r.getAction(NipaCheckoutAction.class);
        assertEquals("c42", a.getValues().get(NipaCheckout.ENV_COMMIT));
    }

    @Test
    void reusesAWorkingCopyOfTheSameProject() throws Exception {
        WorkflowJob p = job("");
        build(p, withEnv(EVENT_ENV + ",'NIPA_BRANCH=main'", "nipaCheckout()"), Result.SUCCESS);
        assertEquals(List.of("clone -b main " + URL + " ."), cli.calls());

        cli.reset();
        WorkflowRun tag = build(p, withEnv(EVENT_ENV + ",'NIPA_TAG=v1.0','NIPA_HEAD_COMMIT=c7'", "nipaCheckout()"),
                Result.SUCCESS);
        assertEquals(List.of("switch --force --tag v1.0"), cli.calls());
        j.assertLogContains("updating the working copy of " + URL, tag);
        j.assertLogContains("checked out tag v1.0", tag);

        cli.reset();
        // no event: back from the detached tag to the branch the copy was cloned on, then update
        build(p, "node { nipaCheckout org: 'acme', project: 'game' }", Result.SUCCESS);
        assertEquals(List.of("switch --force main", "update --force"), cli.calls());

        cli.reset();
        build(p, "node { nipaCheckout org: 'acme', project: 'game', branch: 'dev' }", Result.SUCCESS);
        assertEquals(List.of("switch --force dev", "update --force"), cli.calls());

        cli.reset();
        build(p, "node { nipaCheckout org: 'acme', project: 'game' }", Result.SUCCESS);
        assertEquals(List.of("update --force"), cli.calls(), "attached copies just update");

        cli.reset();
        WorkflowRun sparse = build(p, withEnv(EVENT_ENV + ",'NIPA_BRANCH=dev','NIPA_HEAD_COMMIT=c9'",
                "nipaCheckout(sparse: 'assets')"), Result.SUCCESS);
        assertEquals(List.of("switch --force --commit c9"), cli.calls());
        j.assertLogContains("sparse is applied at clone time only", sparse);

        cli.reset();
        // a pinned event on another branch: switch to that branch first, so the copy records it
        WorkflowRun other = build(p, withEnv(EVENT_ENV + ",'NIPA_BRANCH=feature','NIPA_HEAD_COMMIT=c10'",
                "def co = nipaCheckout()\necho \"co branch=${co.branch}\""), Result.SUCCESS);
        assertEquals(List.of("switch --force feature", "switch --force --commit c10"), cli.calls());
        j.assertLogContains("co branch=feature", other);
        j.assertLogContains("checked out branch feature at commit c10", other);
    }

    @Test
    void cleanDeletesAndClonesAgain() throws Exception {
        WorkflowJob p = job("");
        build(p, "node { nipaCheckout org: 'acme', project: 'game', dir: 'game' }", Result.SUCCESS);
        assertEquals(List.of("clone " + URL + " ."), cli.calls(), "no ref and no event: the default branch");
        FilePath game = j.jenkins.getWorkspaceFor(p).child("game");
        game.child("stale.txt").write("old", "UTF-8");

        cli.reset();
        build(p, "node { nipaCheckout org: 'acme', project: 'game', dir: 'game', clean: true }", Result.SUCCESS);
        assertEquals(List.of("clone " + URL + " ."), cli.calls());
        assertFalse(game.child("stale.txt").exists());
        assertTrue(game.child("marker.txt").exists());

        cli.reset();
        FilePath ws = j.jenkins.getWorkspaceFor(p);
        ws.child("leftover.txt").write("x", "UTF-8");
        build(p, "node { nipaCheckout org: 'acme', project: 'game', clean: true }", Result.SUCCESS);
        assertFalse(ws.child("leftover.txt").exists(), "a clean checkout into the workspace empties it");
        assertTrue(ws.exists());
    }

    @Test
    void explicitCommitAndTag() throws Exception {
        run("node { nipaCheckout org: 'acme', project: 'game', commit: 'abc123', dir: 'a' }", Result.SUCCESS);
        assertEquals(List.of("clone " + URL + " .", "switch --force --commit abc123"), cli.calls());
        cli.reset();
        run(withEnv(EVENT_ENV + ",'NIPA_BRANCH=main','NIPA_HEAD_COMMIT=c1'", "nipaCheckout tag: 'v2'"), Result.SUCCESS);
        assertEquals(List.of("clone " + URL + " .", "switch --force --tag v2"), cli.calls());
        cli.reset();
        // an explicit branch equal to the event branch is pinned; another branch is not
        run(withEnv(EVENT_ENV + ",'NIPA_BRANCH=main','NIPA_HEAD_COMMIT=c1'", "nipaCheckout branch: 'main'"),
                Result.SUCCESS);
        assertEquals(List.of("clone -b main " + URL + " .", "switch --force --commit c1"), cli.calls());
        cli.reset();
        run(withEnv(EVENT_ENV + ",'NIPA_BRANCH=main','NIPA_HEAD_COMMIT=c1'", "nipaCheckout branch: 'release'"),
                Result.SUCCESS);
        assertEquals(List.of("clone -b release " + URL + " ."), cli.calls());
        cli.reset();
        run(withEnv(EVENT_ENV + ",'NIPA_BRANCH=main'", "nipaCheckout commit: 'c5'"), Result.SUCCESS);
        assertEquals(List.of("clone -b main " + URL + " .", "switch --force --commit c5"), cli.calls());
    }

    @Test
    void cliFailuresFailTheBuildWithTheCliMessage() throws Exception {
        WorkflowRun scope = run(withEnv(EVENT_ENV + ",'FAKE_NIPA_FAIL=scope'", "nipaCheckout()"), Result.FAILURE);
        j.assertLogContains("nipa clone failed (exit code 1): Error: service token lacks the \"contents:read\" scope", scope);
        j.assertLogContains("The service token of acme/game (credential 'tok') needs the contents:read scope", scope);
        j.assertLogNotContains(TestSupport.TOKEN, scope);

        WorkflowRun revoked = run(withEnv(EVENT_ENV + ",'FAKE_NIPA_FAIL=revoked'", "nipaCheckout()"), Result.FAILURE);
        j.assertLogContains("Nipa rejected the service token of acme/game", revoked);

        WorkflowRun missing = run(withEnv(EVENT_ENV + ",'FAKE_NIPA_FAIL=missing'", "nipaCheckout branch: 'nope'"),
                Result.FAILURE);
        j.assertLogContains("nipa clone failed (exit code 127): Error: branch \"nope\" not found", missing);
    }

    @Test
    void configurationErrorsAreClear() throws Exception {
        j.assertLogContains("no Nipa project acme/other is configured",
                run("node { nipaCheckout org: 'acme', project: 'other' }", Result.FAILURE));
        j.assertLogContains("no Nipa server with id 'x'",
                run("node { nipaCheckout server: 'x', org: 'acme', project: 'game' }", Result.FAILURE));
        j.assertLogContains("org is not set", run("node { nipaCheckout() }", Result.FAILURE));
        j.assertLogContains("project is not set", run("node { nipaCheckout org: 'acme' }", Result.FAILURE));
        j.assertLogContains("set at most one of branch, tag and commit",
                run("node { nipaCheckout org: 'acme', project: 'game', branch: 'a', tag: 'b' }", Result.FAILURE));
        j.assertLogContains("dir must stay inside the workspace",
                run("node { nipaCheckout org: 'acme', project: 'game', dir: 'a/../../b' }", Result.FAILURE));
        j.assertLogContains("dir must be relative to the workspace",
                run("node { nipaCheckout org: 'acme', project: 'game', dir: '/tmp/x' }", Result.FAILURE));
        j.assertLogContains("no Nipa CLI installation named 'nope'",
                run("node { nipaCheckout org: 'acme', project: 'game', tool: 'nope' }", Result.FAILURE));
        j.assertLogContains("is not empty and not a nipa working copy",
                run("node { writeFile file: 'd/x.txt', text: 'x'; nipaCheckout org: 'acme', project: 'game', dir: 'd' }",
                        Result.FAILURE));
        j.assertLogContains("is a working copy of https://other.example.com/acme/game, not " + URL,
                run("node { writeFile file: 'w/.nipa/config', text: '{\"url\":\"https://other.example.com/acme/game\"}'\n"
                        + " nipaCheckout org: 'acme', project: 'game', dir: 'w' }", Result.FAILURE));
        j.assertLogContains("cannot read",
                run("node { writeFile file: 'w/.nipa/config', text: 'not json'\n"
                        + " nipaCheckout org: 'acme', project: 'game', dir: 'w' }", Result.FAILURE));
        assertTrue(cli.calls().isEmpty(), "nothing reached the CLI");

        NipaServer s = NipaGlobalConfiguration.get().findServer("nipa");
        s.setProjects(List.of(TestSupport.project("acme", "game", "gone", null)));
        j.assertLogContains("has no service token credential",
                run("node { nipaCheckout org: 'acme', project: 'game' }", Result.FAILURE));
    }

    @Test
    void cliLookup() throws Exception {
        // an installation whose home has no nipa
        installation("empty", j.jenkins.getRootDir().getAbsolutePath());
        j.assertLogContains("the nipa CLI was not found at",
                run("node { nipaCheckout org: 'acme', project: 'game' }", Result.FAILURE));
        // no installation: nipa from the build's PATH (e.g. tools {} or withEnv)
        jenkinsDescriptor().setInstallations();
        run("node { withEnv(['PATH+FAKE=" + cli.dir + "']) { nipaCheckout org: 'acme', project: 'game' } }",
                Result.SUCCESS);
        assertEquals(1, cli.calls().size());
        j.assertLogContains("not on the agent's PATH",
                run("node { withEnv(['PATH=/nonexistent']) { nipaCheckout org: 'acme', project: 'game' } }",
                        Result.FAILURE));
        // several installations: tool: picks one
        jenkinsDescriptor().setInstallations(
                new NipaInstallation("a", "/nonexistent", List.<ToolProperty<?>>of()),
                new NipaInstallation("b", cli.dir.toString() + "/", List.<ToolProperty<?>>of()));
        cli.reset();
        run("node { nipaCheckout org: 'acme', project: 'game', tool: 'b', dir: 'b' }", Result.SUCCESS);
        assertEquals(1, cli.calls().size());
        // an installation without a home
        jenkinsDescriptor().setInstallations(new NipaInstallation("nohome", null, List.<ToolProperty<?>>of()));
        j.assertLogContains("has neither an installation directory nor an installer",
                run("node { nipaCheckout org: 'acme', project: 'game' }", Result.FAILURE));
    }

    @Test
    void serverUrlWithAPathIsRefused() throws Exception {
        NipaServer old = NipaGlobalConfiguration.get().findServer("nipa");
        NipaServer prefixed = new NipaServer("nipa", "https://nipa.example.com/nipa/");
        prefixed.setProjects(old.getProjects());
        NipaGlobalConfiguration.get().setServers(List.of(prefixed));
        j.assertLogContains("has a path (nipa); the nipa CLI reads the first two path segments",
                run("node { nipaCheckout org: 'acme', project: 'game' }", Result.FAILURE));
        assertTrue(cli.calls().isEmpty());
        assertEquals("", NipaCheckout.serverPath("https://nipa.example.com/"));
        assertEquals("a/b", NipaCheckout.serverPath("https://nipa.example.com/a/b/"));
        assertEquals("", NipaCheckout.serverPath("https://x y"));
    }

    @Test
    void skipTlsVerifyIsReported() throws Exception {
        NipaGlobalConfiguration.get().findServer("nipa").setSkipTlsVerify(true);
        j.assertLogContains("the nipa CLI still verifies the server certificate",
                run("node { nipaCheckout org: 'acme', project: 'game' }", Result.SUCCESS));
    }

    @Test
    void unitHelpers() throws Exception {
        assertTrue(NipaCheckout.sameProject("https://Nipa.example.com/acme/game", "https://nipa.example.com", "acme", "game"));
        assertTrue(NipaCheckout.sameProject("https://nipa.example.com:443/acme/game/assets", "https://nipa.example.com/",
                "acme", "game"));
        assertFalse(NipaCheckout.sameProject("http://nipa.example.com/acme/game", "https://nipa.example.com", "acme", "game"));
        assertFalse(NipaCheckout.sameProject("https://nipa.example.com:8443/acme/game", "https://nipa.example.com", "acme",
                "game"));
        assertFalse(NipaCheckout.sameProject("https://nipa.example.com/acme/tools", "https://nipa.example.com", "acme",
                "game"));
        assertFalse(NipaCheckout.sameProject("https://nipa.example.com/acme", "https://nipa.example.com", "acme", "game"));
        assertFalse(NipaCheckout.sameProject(null, "https://nipa.example.com", "acme", "game"));
        assertFalse(NipaCheckout.sameProject("https://x y", "https://nipa.example.com", "acme", "game"));
        assertEquals(List.of("a", "b/c", "d"), NipaCheckout.sparsePrefixes(" a, b/c\nd ,"));
        assertTrue(NipaCheckout.sparsePrefixes(null).isEmpty());

        NipaCheckout c = new NipaCheckout();
        assertTrue(c.ref(new EnvVars()).isDefault());
        assertNull(c.ref(new EnvVars("NIPA_TAG", "v1")).cloneBranch());
        assertEquals("v1", c.ref(new EnvVars("NIPA_TAG", "v1", "NIPA_BRANCH", "main")).tag());
        c.dir = "x\\y";
        FilePath ws = new FilePath(j.jenkins.getRootDir());
        assertEquals(ws.child("x/y"), c.target(ws));
        c.dir = ".";
        assertEquals(ws, c.target(ws));
        c.dir = "C:\\x";
        assertThrows(AbortException.class, () -> c.target(ws));

        try (MaskingOutputStream m = new MaskingOutputStream(new java.io.ByteArrayOutputStream(), "sek", null, "")) {
            assertEquals("a **** b ****", m.mask("a sek b sek"));
            assertNull(m.lastLine());
        }
        File empty = Files.createTempDirectory("nipa-path").toFile();
        assertNull(new NipaCheckout.FindOnPath(empty.getAbsolutePath() + File.pathSeparator, "nipa").call());
        assertNull(new NipaCheckout.FindOnPath(null, "nipa").call());
    }

    @Test
    void descriptorsAndFreestyleRoundtrip() throws Exception {
        NipaCheckoutStep.DescriptorImpl d = j.jenkins.getDescriptorByType(NipaCheckoutStep.DescriptorImpl.class);
        assertEquals("nipaCheckout", d.getFunctionName());
        assertEquals("Check out a Nipa project", d.getDisplayName());
        assertEquals(1, d.doFillServerItems(null).size());
        assertEquals(1, d.doFillToolItems(null).size());
        WorkflowJob p = job("");
        assertEquals(2, d.doFillServerItems(p).size());
        assertEquals(2, d.doFillToolItems(p).size());

        NipaCheckoutStep s = new NipaCheckoutStep();
        s.setServer(" nipa ");
        s.setOrg("acme");
        s.setProject("game");
        s.setBranch("main");
        s.setTag(" ");
        s.setCommit("c1");
        s.setDir("game");
        s.setSparse("a,b");
        s.setTool("fake");
        s.setClean(true);
        assertEquals("nipa", s.getServer());
        assertEquals("acme", s.getOrg());
        assertEquals("game", s.getProject());
        assertEquals("main", s.getBranch());
        assertNull(s.getTag());
        assertEquals("c1", s.getCommit());
        assertEquals("game", s.getDir());
        assertEquals("a,b", s.getSparse());
        assertEquals("fake", s.getTool());
        assertTrue(s.isClean());

        hudson.model.FreeStyleProject f = j.createFreeStyleProject();
        NipaCheckoutBuilder b = new NipaCheckoutBuilder();
        b.setServer("nipa");
        b.setOrg("acme");
        b.setProject("game");
        b.setBranch("main");
        b.setTag("v1");
        b.setCommit("c1");
        b.setDir("game");
        b.setSparse("assets");
        b.setTool("fake");
        b.setClean(true);
        f.getBuildersList().add(b);
        j.configRoundtrip(f);
        NipaCheckoutBuilder after = f.getBuildersList().get(NipaCheckoutBuilder.class);
        j.assertEqualDataBoundBeans(b, after);
        NipaCheckoutBuilder.DescriptorImpl bd = j.jenkins.getDescriptorByType(NipaCheckoutBuilder.DescriptorImpl.class);
        assertEquals("Check out from Nipa", bd.getDisplayName());
        assertTrue(bd.isApplicable(hudson.model.FreeStyleProject.class));
        assertEquals(2, bd.doFillServerItems(f).size());
        assertEquals(2, bd.doFillToolItems(f).size());
    }
}
