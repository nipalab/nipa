package io.nipalab.jenkins.nipa;

import static io.nipalab.jenkins.nipa.NipaSCMSourceTest.P;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import hudson.model.Action;
import hudson.model.FreeStyleBuild;
import hudson.model.FreeStyleProject;
import hudson.model.TaskListener;
import java.util.List;
import java.util.Map;
import jenkins.branch.BranchSource;
import jenkins.scm.api.metadata.ObjectMetadataAction;
import org.jenkinsci.plugins.workflow.job.WorkflowJob;
import org.jenkinsci.plugins.workflow.job.WorkflowRun;
import org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.jvnet.hudson.test.JenkinsRule;
import org.jvnet.hudson.test.junit.jupiter.WithJenkins;

/** Links to the Nipa web UI: Multibranch metadata actions and build page links. */
@WithJenkins
class NipaLinksTest {
    private JenkinsRule j;
    private FakeNipa nipa;
    private String web;

    @BeforeEach
    void setUp(JenkinsRule rule) throws Exception {
        j = rule;
        j.jenkins.setQuietPeriod(0);
        nipa = new FakeNipa();
        TestSupport.configureServer(nipa.url() + "/");
        NipaSCMSourceTest.project(nipa);
        web = nipa.url() + "/acme/game";
    }

    @AfterEach
    void tearDown() {
        nipa.close();
    }

    private static <T> T only(List<Action> actions, Class<T> type) {
        List<T> found = actions.stream().filter(type::isInstance).map(type::cast).toList();
        assertEquals(1, found.size(), actions.toString());
        return found.get(0);
    }

    @Test
    void webRoutes() {
        String p = NipaWebLinks.project("https://nipa.example.com/", "acme", "my game");
        assertEquals("https://nipa.example.com/acme/my%20game", p);
        assertEquals(p + "/tree/release%2F1.0", NipaWebLinks.branch(p, "release/1.0"));
        assertEquals(p + "/tags", NipaWebLinks.tags(p));
        assertEquals(p + "/merges/3", NipaWebLinks.mergeRequest(p, 3));
        assertEquals(p + "/commits/abc", NipaWebLinks.commit(p, "abc"));
        assertNull(NipaWebLinks.configured(null, "gone", "old"));
        assertEquals(web, NipaWebLinks.configured("nipa", "acme", "game"));
    }

    @Test
    void sourceAndHeadMetadata() throws Exception {
        NipaSCMSource s = new NipaSCMSource("acme", "game");
        List<Action> source = s.fetchActions(null, TaskListener.NULL);
        assertEquals(web, only(source, ObjectMetadataAction.class).getObjectUrl());
        NipaLinkAction link = only(source, NipaLinkAction.class);
        assertEquals("View project in Nipa", link.getDisplayName());
        assertEquals(web, link.getUrlName());
        assertEquals(web, link.getUrl());
        assertEquals(NipaLinkAction.ICON, link.getIconFileName());

        List<Action> mr = s.fetchActions(new NipaMergeRequestSCMHead(3, "feature", "main", "Fix crash"), null,
                TaskListener.NULL);
        ObjectMetadataAction meta = only(mr, ObjectMetadataAction.class);
        assertEquals("Fix crash", meta.getObjectDisplayName());
        assertEquals(web + "/merges/3", meta.getObjectUrl());
        assertEquals(new NipaLinkAction("View merge request in Nipa", web + "/merges/3"), only(mr, NipaLinkAction.class));

        List<Action> tag = s.fetchActions(new NipaTagSCMHead("v1", 0L), null, TaskListener.NULL);
        assertEquals(web + "/tags", only(tag, ObjectMetadataAction.class).getObjectUrl());
        List<Action> branch = s.fetchActions(new NipaBranchSCMHead("release/1"), null, TaskListener.NULL);
        assertEquals(web + "/tree/release%2F1", only(branch, NipaLinkAction.class).getUrl());

        // a project that is not configured has no URL; an MR keeps its title
        NipaSCMSource gone = new NipaSCMSource("gone", "old");
        assertTrue(gone.fetchActions(null, TaskListener.NULL).isEmpty());
        assertTrue(gone.fetchActions(new NipaBranchSCMHead("main"), null, TaskListener.NULL).isEmpty());
        List<Action> untitled = gone.fetchActions(new NipaMergeRequestSCMHead(3, "f", "main", "T"), null,
                TaskListener.NULL);
        assertEquals(1, untitled.size());
        assertNull(only(untitled, ObjectMetadataAction.class).getObjectUrl());
    }

    @Test
    void multibranchJobsAndBuildsLinkToNipa() throws Exception {
        org.junit.jupiter.api.Assumptions.assumeTrue(!hudson.Functions.isWindows(), "the fake nipa CLI is a shell script");
        nipa.on("GET " + P + "/blob?rev=c1&path=Jenkinsfile", 200, "echo 'no checkout'");
        nipa.on("GET " + P + "/blob?rev=c2&path=Jenkinsfile", 200, "echo 'no checkout'");
        nipa.on("POST " + P + "/merge-requests/3/checks", 200, "{}");
        WorkflowMultiBranchProject mp = j.createProject(WorkflowMultiBranchProject.class, "game");
        mp.getSourcesList().add(new BranchSource(new NipaSCMSource("acme", "game")));
        mp.scheduleBuild2(0).getFuture().get();
        j.waitUntilNoActivity();

        WorkflowJob mr = mp.getItem("MR-3");
        assertEquals("Fix crash (#3)", mr.getDisplayName());
        assertEquals(web + "/merges/3", mr.getAction(ObjectMetadataAction.class).getObjectUrl());
        assertEquals(web + "/merges/3", mr.getAction(NipaLinkAction.class).getUrl());
        assertEquals(web + "/tree/main", mp.getItem("main").getAction(NipaLinkAction.class).getUrl());

        WorkflowRun run = j.assertBuildStatusSuccess(mr.getLastBuild());
        NipaLinkAction commit = run.getAction(NipaLinkAction.class);
        assertEquals(NipaRunLinks.COMMIT, commit.getDisplayName());
        assertEquals(web + "/commits/c2", commit.getUrl());
        String page = j.createWebClient().getPage(run).getWebResponse().getContentAsString();
        assertTrue(page.contains("href=\"" + web + "/commits/c2\""), page);
        String job = j.createWebClient().getPage(mr).getWebResponse().getContentAsString();
        assertTrue(job.contains("View merge request in Nipa"), job);
    }

    @Test
    void webhookBuildsLinkTheMergeRequestAndCommit() throws Exception {
        FreeStyleProject p = j.createFreeStyleProject();
        FreeStyleBuild b = j.assertBuildStatusSuccess(p.scheduleBuild2(0, new NipaEnvironmentAction(Map.of(
                "NIPA_SERVER", "nipa", "NIPA_ORG", "acme", "NIPA_PROJECT", "game",
                "NIPA_MR_NUMBER", "3", "NIPA_HEAD_COMMIT", "c2"))));
        List<Action> links = b.getActions(NipaLinkAction.class).stream().map(Action.class::cast).toList();
        assertEquals(List.of(new NipaLinkAction(NipaRunLinks.MERGE_REQUEST, web + "/merges/3"),
                new NipaLinkAction(NipaRunLinks.COMMIT, web + "/commits/c2")), links);
        String page = j.createWebClient().getPage(b).getWebResponse().getContentAsString();
        assertTrue(page.contains("View merge request in Nipa"), page);

        // a push build: commit only; unknown project or no values: no links
        FreeStyleBuild push = j.assertBuildStatusSuccess(p.scheduleBuild2(0, new NipaEnvironmentAction(Map.of(
                "NIPA_ORG", "acme", "NIPA_PROJECT", "game", "NIPA_MR_NUMBER", "", "NIPA_HEAD_COMMIT", "c9"))));
        assertEquals(web + "/commits/c9", push.getAction(NipaLinkAction.class).getUrl());
        FreeStyleBuild gone = j.assertBuildStatusSuccess(p.scheduleBuild2(0, new NipaEnvironmentAction(Map.of(
                "NIPA_ORG", "gone", "NIPA_PROJECT", "old", "NIPA_HEAD_COMMIT", "c9"))));
        assertNull(gone.getAction(NipaLinkAction.class));
        FreeStyleBuild empty = j.assertBuildStatusSuccess(p.scheduleBuild2(0, new NipaEnvironmentAction(Map.of(
                "NIPA_ORG", "acme", "NIPA_PROJECT", "game", "NIPA_MR_NUMBER", "x"))));
        assertNull(empty.getAction(NipaLinkAction.class));
    }

    @Test
    void checkoutBuildsLinkWhatWasCheckedOut() throws Exception {
        FreeStyleProject p = j.createFreeStyleProject();
        FreeStyleBuild b = j.buildAndAssertSuccess(p);
        assertNull(b.getAction(NipaLinkAction.class));
        NipaRunLinks factory = new NipaRunLinks();
        assertEquals(hudson.model.Run.class, factory.type());
        assertEquals(NipaLinkAction.class, factory.actionType());

        b.addAction(new NipaCheckoutAction(Map.of(NipaCheckout.ENV_BRANCH, "main", NipaCheckout.ENV_COMMIT, "c1"), web));
        assertEquals(List.of(new NipaLinkAction(NipaRunLinks.COMMIT, web + "/commits/c1")), factory.createFor(b));
        b.addOrReplaceAction(new NipaCheckoutAction(Map.of(NipaCheckout.ENV_TAG, "v1", NipaCheckout.ENV_COMMIT, ""), web));
        assertEquals(List.of(new NipaLinkAction("View tags in Nipa", web + "/tags")), factory.createFor(b));
        b.addOrReplaceAction(new NipaCheckoutAction(Map.of(NipaCheckout.ENV_BRANCH, "dev"), web));
        assertEquals(List.of(new NipaLinkAction("View branch in Nipa", web + "/tree/dev")), factory.createFor(b));
        b.addOrReplaceAction(new NipaCheckoutAction(Map.of(), web));
        assertTrue(factory.createFor(b).isEmpty());
        // written by an older plugin version: no project URL, no link
        b.addOrReplaceAction(new NipaCheckoutAction(Map.of(NipaCheckout.ENV_COMMIT, "c1")));
        assertNull(b.getAction(NipaCheckoutAction.class).getProjectUrl());
        assertTrue(factory.createFor(b).isEmpty());
    }

    @Test
    void linkActionValueSemantics() {
        NipaLinkAction a = new NipaLinkAction("A", "u");
        assertEquals(a, new NipaLinkAction("A", "u"));
        assertEquals(a.hashCode(), new NipaLinkAction("A", "u").hashCode());
        assertNotEquals(a, new NipaLinkAction("A", "v"));
        assertNotEquals(a, "A u");
        assertEquals("A u", a.toString());
        assertNotNull(a.getIconFileName());
        assertInstanceOf(Action.class, a);
    }
}
