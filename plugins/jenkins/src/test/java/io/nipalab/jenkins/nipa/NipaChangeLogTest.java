package io.nipalab.jenkins.nipa;

import static io.nipalab.jenkins.nipa.NipaSCMSourceTest.P;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import hudson.Functions;
import hudson.model.TaskListener;
import hudson.model.User;
import hudson.scm.ChangeLogSet;
import hudson.tools.ToolProperty;
import hudson.util.StreamTaskListener;
import java.io.ByteArrayOutputStream;
import java.io.File;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.List;
import jenkins.branch.BranchSource;
import jenkins.model.Jenkins;
import org.htmlunit.html.HtmlPage;
import org.jenkinsci.plugins.workflow.job.WorkflowJob;
import org.jenkinsci.plugins.workflow.job.WorkflowRun;
import org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.jvnet.hudson.test.JenkinsRule;
import org.jvnet.hudson.test.junit.jupiter.WithJenkins;

/** Changelogs of Multibranch builds ({@link NipaChangeLog}, parser, set, browser). */
@WithJenkins
class NipaChangeLogTest {
    private static final String JENKINSFILE = "node { checkout scm }";

    private JenkinsRule j;
    private FakeNipa nipa;

    @BeforeEach
    void setUp(JenkinsRule rule) throws Exception {
        j = rule;
        j.jenkins.setQuietPeriod(0);
        nipa = new FakeNipa();
        TestSupport.configureServer(nipa.url());
        NipaSCMSourceTest.project(nipa);
        nipa.on("GET " + P + "/blob?rev=c1&path=Jenkinsfile", 200, JENKINSFILE);
    }

    @AfterEach
    void tearDown() {
        nipa.close();
    }

    private WorkflowJob mainJob() throws Exception {
        assumeTrue(!Functions.isWindows(), "the fake nipa CLI is a shell script");
        FakeCli cli = new FakeCli(j.jenkins.getRootDir());
        Jenkins.get().getDescriptorByType(NipaInstallation.DescriptorImpl.class)
                .setInstallations(new NipaInstallation("fake", cli.dir.toString(), List.<ToolProperty<?>>of()));
        WorkflowMultiBranchProject mp = j.createProject(WorkflowMultiBranchProject.class, "game");
        NipaSCMSource source = new NipaSCMSource("acme", "game");
        source.setTraits(List.of(new NipaBranchDiscoveryTrait(NipaBranchDiscoveryTrait.ALL_BRANCHES)));
        mp.getSourcesList().add(new BranchSource(source));
        mp.scheduleBuild2(0).getFuture().get();
        j.waitUntilNoActivity();
        WorkflowJob main = mp.getItem("main");
        j.assertBuildStatusSuccess(main.getLastBuild());
        return main;
    }

    /** main moves from c1 to {@code head}; a reindex builds it. */
    private WorkflowRun moveMainTo(WorkflowJob main, String head) throws Exception {
        nipa.on("GET " + P + "/branches", 200, "[{\"name\":\"main\",\"commit_id\":\"" + head + "\"}]");
        nipa.on("GET " + P + "/tree?rev=" + head, 200,
                "{\"path\":\"\",\"entries\":[{\"name\":\"Jenkinsfile\",\"path\":\"Jenkinsfile\",\"type\":\"file\"}]}");
        nipa.on("GET " + P + "/blob?rev=" + head + "&path=Jenkinsfile", 200, JENKINSFILE);
        nipa.on("GET " + P + "/commits?branch=main&limit=1", 200, "[{\"id\":\"" + head + "\"}]");
        int before = main.getLastBuild().getNumber();
        ((WorkflowMultiBranchProject) main.getParent()).scheduleBuild2(0).getFuture().get();
        j.waitUntilNoActivity();
        WorkflowRun run = main.getLastBuild();
        assertEquals(before + 1, run.getNumber());
        return j.assertBuildStatusSuccess(run);
    }

    private static String commit(String id, String message, String author, String createdAt) {
        return "{\"id\":\"" + id + "\",\"message\":\"" + message + "\",\"author_name\":\"" + author
                + "\",\"author_email\":\"" + author + "@example.com\",\"created_at\":\"" + createdAt + "\"}";
    }

    @Test
    void secondBuildListsTheCommitsSinceTheFirst() throws Exception {
        WorkflowJob main = mainJob();
        WorkflowRun first = main.getLastBuild();
        assertTrue(first.getChangeSets().isEmpty() || first.getChangeSets().get(0).isEmptySet());

        User.getById("alice", true);
        nipa.on("GET " + P + "/commits?branch=main&start=c5&limit=101", 200, "["
                + commit("c5", "Fix <the> crash\\n\\nlong text", "alice", "2026-12-01T10:00:00Z") + ","
                + commit("c4", "Add level", "bob", "2026-11-30T10:00:00Z") + ","
                + commit("c1", "Base", "alice", "2026-11-01T10:00:00Z") + ","
                + commit("c0", "Older", "alice", "2026-10-01T10:00:00Z") + "]");
        WorkflowRun run = moveMainTo(main, "c5");

        List<ChangeLogSet<? extends ChangeLogSet.Entry>> sets = run.getChangeSets();
        assertEquals(1, sets.size());
        NipaChangeLogSet set = assertInstanceOf(NipaChangeLogSet.class, sets.get(0));
        assertEquals("nipa", set.getKind());
        assertFalse(set.isEmptySet());
        List<NipaChangeLogSet.Entry> entries = set.getLogs();
        assertEquals(2, entries.size());
        NipaChangeLogSet.Entry c5 = entries.get(0);
        assertEquals("c5", c5.getCommitId());
        assertEquals("Fix <the> crash\n\nlong text", c5.getMsg());
        assertEquals("alice", c5.getAuthorName());
        assertEquals("alice@example.com", c5.getAuthorEmail());
        assertEquals("alice", c5.getAuthor().getId());
        assertEquals(1796119200000L, c5.getTimestamp());
        assertTrue(c5.getAffectedPaths().isEmpty());
        NipaChangeLogSet.Entry c4 = entries.get(1);
        assertEquals(User.getUnknown(), c4.getAuthor(), "bob is no Jenkins user and is not created");
        assertNull(User.getById("bob", false));

        NipaRepositoryBrowser browser = assertInstanceOf(NipaRepositoryBrowser.class, set.getBrowser());
        assertEquals(nipa.url() + "/acme/game", browser.getProjectUrl());
        assertEquals(nipa.url() + "/acme/game/commits/c5", browser.getChangeSetLink(c5).toString());

        // the Changes page and the build page summary render with links into Nipa
        JenkinsRule.WebClient wc = j.createWebClient();
        HtmlPage changes = wc.getPage(run, "changes");
        String html = changes.getWebResponse().getContentAsString();
        assertTrue(changes.asNormalizedText().contains("Fix <the> crash"), html);
        assertFalse(html.contains("<the>"), "commit messages are escaped");
        assertTrue(html.contains("href=\"" + nipa.url() + "/acme/game/commits/c5\""), html);
        assertTrue(html.contains("by alice"), html);
        String page = wc.getPage(run).getWebResponse().getContentAsString();
        assertTrue(page.contains("Add level"), page);
        assertTrue(page.contains("href=\"" + nipa.url() + "/acme/game/commits/c4\""), page);
        // and the build page links the built commit
        assertTrue(page.contains("View commit in Nipa"), page);
    }

    @Test
    void cappedAndMissingPreviousCommit() throws Exception {
        WorkflowJob main = mainJob();
        StringBuilder many = new StringBuilder("[");
        for (int i = 0; i <= NipaChangeLog.MAX_ENTRIES; i++) {
            many.append(i == 0 ? "" : ",").append(commit("x" + i, "m" + i, "alice", "2026-12-01T10:00:00Z"));
        }
        nipa.on("GET " + P + "/commits?branch=main&start=x0&limit=101", 200, many.append(']').toString());
        WorkflowRun capped = moveMainTo(main, "x0");
        j.assertLogContains("Nipa: changelog capped at 100 commits (the previous build was at c1)", capped);
        assertEquals(100, ((NipaChangeLogSet) capped.getChangeSets().get(0)).getLogs().size());

        // the branch was reset: x0 is not in the history of y1
        nipa.on("GET " + P + "/commits?branch=main&start=y1&limit=101", 200,
                "[" + commit("y1", "rewritten", "alice", "") + "]");
        WorkflowRun reset = moveMainTo(main, "y1");
        j.assertLogContains("the previous build's commit x0 is not in the history of y1; the changelog is empty", reset);
        assertTrue(reset.getChangeSets().isEmpty() || reset.getChangeSets().get(0).isEmptySet());

        // the commit log cannot be read: no changelog, the build goes on
        nipa.on("GET " + P + "/commits?branch=main&start=z1&limit=101", 500, "{\"error\":\"boom\"}");
        WorkflowRun broken = moveMainTo(main, "z1");
        j.assertLogContains("Nipa: no changelog:", broken);
        j.assertLogContains("boom", broken);
    }

    @Test
    void computeStopsAtThePreviousCommit() throws Exception {
        NipaApiClient client = new NipaApiClient(nipa.url(), TestSupport.TOKEN, false);
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        TaskListener listener = new StreamTaskListener(out, StandardCharsets.UTF_8);
        // tags: the history is read without a branch, from the tag's commit
        nipa.on("GET " + P + "/commits?start=t2&limit=101", 200,
                "[" + commit("t2", "two", "a", "") + "," + commit("t1", "one", "a", "") + "]");
        List<NipaChangeLogSet.Record> r = NipaChangeLog.compute(client, "acme", "game", null, "t2", "t1", listener);
        assertEquals(1, r.size());
        assertEquals("t2", r.get(0).id());
        assertEquals(0L, r.get(0).timestamp());
        // first build and an unchanged commit: no call, no entries
        int calls = nipa.requests.size();
        assertTrue(NipaChangeLog.compute(client, "acme", "game", "main", "t2", null, listener).isEmpty());
        assertTrue(NipaChangeLog.compute(client, "acme", "game", "main", "t2", "t2", listener).isEmpty());
        assertEquals(calls, nipa.requests.size());

        File file = new File(j.jenkins.getRootDir(), "changelog.json");
        NipaChangeLog.write(file, r);
        ChangeLogSet<?> parsed = new NipaChangeLogParser().parse(null, null, file);
        ChangeLogSet.Entry e = parsed.iterator().next();
        assertEquals("two", e.getMsg());
        assertEquals(-1, e.getTimestamp());
        Files.writeString(file.toPath(), "");
        assertTrue(new NipaChangeLogParser().parse(null, null, file).isEmptySet());
        assertTrue(new NipaChangeLogParser().parse(null, null, new File(file.getParentFile(), "missing")).isEmptySet());
    }

    @Test
    void entryWithoutAuthorOrIdAndBrowserOnBlankIds() throws Exception {
        NipaChangeLogSet set = new NipaChangeLogSet(null, null,
                List.of(new NipaChangeLogSet.Record("", null, null, null, 0)));
        NipaChangeLogSet.Entry e = set.getLogs().get(0);
        assertEquals("", e.getMsg());
        assertEquals("unknown", e.getAuthorName());
        assertEquals(User.getUnknown(), e.getAuthor());
        NipaRepositoryBrowser b = new NipaRepositoryBrowser("https://nipa.example.com/acme/game/");
        assertEquals("https://nipa.example.com/acme/game", b.getProjectUrl());
        assertNull(b.getChangeSetLink(e));
        assertEquals("Nipa", j.jenkins.getDescriptorByType(NipaRepositoryBrowser.DescriptorImpl.class).getDisplayName());
    }

    @Test
    void scmBrowserNeedsAConfiguredProject() {
        NipaSCM scm = new NipaSCM("acme", "game");
        assertEquals(nipa.url() + "/acme/game", scm.getBrowser().getProjectUrl());
        assertInstanceOf(NipaChangeLogParser.class, scm.createChangeLogParser());
        assertNull(new NipaSCM("gone", "old").getBrowser());
    }
}
