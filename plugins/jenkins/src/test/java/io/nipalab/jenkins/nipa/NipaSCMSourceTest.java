package io.nipalab.jenkins.nipa;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import hudson.AbortException;
import hudson.model.TaskListener;
import hudson.scm.PollingResult;
import hudson.scm.SCMRevisionState;
import hudson.util.FormValidation;
import hudson.util.ListBoxModel;
import java.io.FileNotFoundException;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import jenkins.scm.api.SCMEvent;
import jenkins.scm.api.SCMFile;
import jenkins.scm.api.SCMFileSystem;
import jenkins.scm.api.SCMHead;
import jenkins.scm.api.SCMHeadCategory;
import jenkins.scm.api.SCMHeadObserver;
import jenkins.scm.api.SCMProbeStat;
import jenkins.scm.api.SCMRevision;
import jenkins.scm.api.SCMSourceCriteria;
import jenkins.scm.api.metadata.ObjectMetadataAction;
import jenkins.scm.api.mixin.ChangeRequestCheckoutStrategy;
import jenkins.scm.api.trait.SCMSourceTrait;
import jenkins.scm.impl.ChangeRequestSCMHeadCategory;
import jenkins.scm.impl.TagSCMHeadCategory;
import jenkins.scm.impl.trait.RegexSCMHeadFilterTrait;
import jenkins.scm.impl.trait.WildcardSCMHeadFilterTrait;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.jvnet.hudson.test.JenkinsRule;
import org.jvnet.hudson.test.junit.jupiter.WithJenkins;

@WithJenkins
class NipaSCMSourceTest {
    static final String P = "/api/v1/orgs/acme/projects/game";

    private JenkinsRule j;
    private FakeNipa nipa;

    @BeforeEach
    void setUp(JenkinsRule rule) throws Exception {
        j = rule;
        nipa = new FakeNipa();
        TestSupport.configureServer(nipa.url());
        project(nipa);
    }

    @AfterEach
    void tearDown() {
        nipa.close();
    }

    /** main@c1 and feature@c2 have a Jenkinsfile, dev@c3 does not; MR !3 feature → main; tag v1@c1. */
    static void project(FakeNipa nipa) {
        nipa.on("GET " + P + "/branches", 200, "[{\"name\":\"main\",\"commit_id\":\"c1\",\"is_default\":true},"
                + "{\"name\":\"feature\",\"commit_id\":\"c2\"},{\"name\":\"dev\",\"commit_id\":\"c3\"},"
                + "{\"name\":\"empty\",\"commit_id\":\"\"}]");
        nipa.on("GET " + P + "/merge-requests?limit=100&status=open", 200, "{\"merge_requests\":["
                + "{\"number\":3,\"status\":\"open\",\"source_branch\":\"feature\",\"target_branch\":\"main\",\"title\":\"Fix crash\"},"
                + "{\"number\":4,\"status\":\"open\",\"source_branch\":\"gone\",\"target_branch\":\"main\"}]}");
        nipa.on("GET " + P + "/tags", 200, "[{\"name\":\"v1\",\"commit_id\":\"c1\",\"created_at\":\"2025-11-08T12:00:00Z\"},"
                + "{\"name\":\"broken\",\"commit_id\":\"\"}]");
        String withJenkinsfile = "{\"path\":\"\",\"entries\":[{\"name\":\"Jenkinsfile\",\"path\":\"Jenkinsfile\",\"type\":\"file\"},"
                + "{\"name\":\"src\",\"path\":\"src\",\"type\":\"tree\"},{\"name\":\"lib\",\"path\":\"lib\",\"type\":\"external\"}]}";
        nipa.on("GET " + P + "/tree?rev=c1", 200, withJenkinsfile);
        nipa.on("GET " + P + "/tree?rev=c2", 200, withJenkinsfile);
        nipa.on("GET " + P + "/tree?rev=c3", 200, "{\"path\":\"\",\"entries\":[{\"name\":\"README\",\"path\":\"README\",\"type\":\"file\"}]}");
        nipa.on("GET " + P + "/tree?rev=c1&path=src", 200,
                "{\"path\":\"src\",\"entries\":[{\"name\":\"a.c\",\"path\":\"src/a.c\",\"type\":\"file\"}]}");
        nipa.on("GET " + P + "/blob?rev=c1&path=Jenkinsfile", 200, "echo 'main'");
        nipa.on("GET " + P + "/blob?rev=c1&path=src%2Fa.c", 200, "int main;");
        nipa.on("GET " + P + "/commits?branch=main&limit=1", 200, "[{\"id\":\"c1\"}]");
        nipa.on("GET " + P + "/commits?branch=feature&limit=1", 200, "[{\"id\":\"c2\"}]");
        nipa.on("GET " + P + "/merge-requests/3", 200,
                "{\"number\":3,\"status\":\"open\",\"source_branch\":\"feature\",\"target_branch\":\"main\",\"title\":\"Fix crash\"}");
        nipa.on("GET " + P + "/merge-requests/9", 200,
                "{\"number\":9,\"status\":\"closed\",\"source_branch\":\"old\",\"target_branch\":\"main\"}");
        nipa.on("GET " + P + "/tags/v1", 200, "{\"name\":\"v1\",\"commit_id\":\"c1\",\"created_at\":\"2025-11-08T12:00:00Z\"}");
    }

    private static NipaSCMSource source(SCMSourceTrait... traits) {
        NipaSCMSource s = new NipaSCMSource("acme", "game");
        if (traits.length > 0) {
            s.setTraits(List.of(traits));
        }
        return s;
    }

    private static Map<String, String> discover(NipaSCMSource s, SCMSourceCriteria criteria) throws Exception {
        Map<SCMHead, SCMRevision> found = s.fetch(criteria, SCMHeadObserver.collect(), TaskListener.NULL).result();
        Map<String, String> out = new HashMap<>();
        found.forEach((h, r) -> out.put(h.getName(), r.toString()));
        return out;
    }

    @Test
    void defaultsDiscoverBranchesWithoutMergeRequestsAndMergeRequests() throws Exception {
        NipaSCMSource s = source();
        assertEquals(3, s.getTraits().size());
        Map<String, String> found = discover(s, null);
        // feature is MR !3's source: built as MR-3 only; MR-4's source branch is gone; tags are off
        assertEquals(Map.of("main", "c1", "dev", "c3", "MR-3", "c2"), found);
    }

    @Test
    void allBranchesAndTags() throws Exception {
        Map<SCMHead, SCMRevision> found = source(new NipaBranchDiscoveryTrait(NipaBranchDiscoveryTrait.ALL_BRANCHES),
                new NipaTagDiscoveryTrait()).fetch(SCMHeadObserver.collect(), TaskListener.NULL).result();
        Set<String> names = new TreeSet<>();
        for (Map.Entry<SCMHead, SCMRevision> e : found.entrySet()) {
            names.add(e.getKey().getName());
            if (e.getKey() instanceof NipaTagSCMHead t) {
                assertEquals(1762603200000L, t.getTimestamp());
                assertEquals("Tag", t.getPronoun());
            }
        }
        assertEquals(Set.of("main", "feature", "dev", "v1"), names);
    }

    @Test
    void onlyMergeRequestBranches() throws Exception {
        assertEquals(Map.of("feature", "c2"),
                discover(source(new NipaBranchDiscoveryTrait(NipaBranchDiscoveryTrait.ONLY_MR_BRANCHES)), null));
        assertEquals(NipaBranchDiscoveryTrait.EXCLUDE_MR_BRANCHES, new NipaBranchDiscoveryTrait(42).getStrategyId());
    }

    @Test
    void mergeRequestsOnlyNeedNoBranchFilter() throws Exception {
        assertEquals(Map.of("MR-3", "c2"), discover(source(new NipaMergeRequestDiscoveryTrait()), null));
        assertEquals(Map.of("v1", "c1"), discover(source(new NipaTagDiscoveryTrait()), null));
    }

    @Test
    void builtInNameFiltersWork() throws Exception {
        assertEquals(Map.of("main", "c1", "MR-3", "c2"), discover(source(
                new NipaBranchDiscoveryTrait(NipaBranchDiscoveryTrait.EXCLUDE_MR_BRANCHES),
                new NipaMergeRequestDiscoveryTrait(), new RegexSCMHeadFilterTrait("main|MR-.*")), null));
        assertEquals(Map.of("dev", "c3"), discover(source(
                new NipaBranchDiscoveryTrait(NipaBranchDiscoveryTrait.ALL_BRANCHES),
                new WildcardSCMHeadFilterTrait("d*", "")), null));
    }

    @Test
    void criteriaProbeTheJenkinsfileOverRest() throws Exception {
        SCMSourceCriteria jenkinsfile = (probe, listener) ->
                probe.stat("Jenkinsfile").getType() == SCMFile.Type.REGULAR_FILE;
        assertEquals(Map.of("main", "c1", "MR-3", "c2"), discover(source(), jenkinsfile));
    }

    @Test
    void mergeRequestHeads() throws Exception {
        Map<SCMHead, SCMRevision> found = source(new NipaMergeRequestDiscoveryTrait())
                .fetch(SCMHeadObserver.collect(), TaskListener.NULL).result();
        NipaMergeRequestSCMHead mr = (NipaMergeRequestSCMHead) found.keySet().iterator().next();
        assertEquals("3", mr.getId());
        assertEquals(3, mr.getNumber());
        assertEquals("feature", mr.getOriginName());
        assertEquals("feature", mr.getSourceBranch());
        assertEquals("main", mr.getTarget().getName());
        assertEquals("Fix crash", mr.getTitle());
        assertEquals(ChangeRequestCheckoutStrategy.HEAD, mr.getCheckoutStrategy());
        assertEquals("Merge Request", mr.getPronoun());
        assertEquals(3, NipaMergeRequestSCMHead.parseNumber("MR-3"));
        assertEquals(0, NipaMergeRequestSCMHead.parseNumber("MR-x"));
        assertEquals(0, NipaMergeRequestSCMHead.parseNumber("MR-0"));
        assertEquals(0, NipaMergeRequestSCMHead.parseNumber("main"));
        assertEquals(new NipaMergeRequestSCMHead(3, "feature", "main", null), mr);
        List<hudson.model.Action> actions = source().fetchActions(mr, null, TaskListener.NULL);
        assertEquals("Fix crash", ((ObjectMetadataAction) actions.get(0)).getObjectDisplayName());
        // since phase 4 a branch has no display name but its web UI URL
        List<hudson.model.Action> branch = source().fetchActions(new NipaBranchSCMHead("main"), null, TaskListener.NULL);
        assertNull(((ObjectMetadataAction) branch.get(0)).getObjectDisplayName());
        assertEquals(nipa.url() + "/acme/game/tree/main", ((ObjectMetadataAction) branch.get(0)).getObjectUrl());
    }

    @Test
    void retrievesSingleHeads() throws Exception {
        NipaSCMSource s = source();
        assertEquals("c1", s.fetch(new NipaBranchSCMHead("main"), TaskListener.NULL).toString());
        assertEquals("c2", s.fetch(new NipaMergeRequestSCMHead(3, "feature", "main", null), TaskListener.NULL).toString());
        assertEquals("c1", s.fetch(new NipaTagSCMHead("v1", 0), TaskListener.NULL).toString());
        assertNull(s.fetch(new NipaBranchSCMHead("nope"), TaskListener.NULL));
        assertNull(s.fetch(new NipaMergeRequestSCMHead(9, "old", "main", null), TaskListener.NULL));
        nipa.on("GET " + P + "/commits?branch=boom&limit=1", 500, "{\"error\":\"db down\"}");
        assertThrows(NipaApiException.class, () -> s.fetch(new NipaBranchSCMHead("boom"), TaskListener.NULL));
    }

    @Test
    void retrievesByName() throws Exception {
        NipaSCMSource s = source();
        SCMRevision mr = s.fetch("MR-3", TaskListener.NULL, null);
        assertInstanceOf(NipaMergeRequestSCMHead.class, mr.getHead());
        assertEquals("c2", mr.toString());
        assertInstanceOf(NipaBranchSCMHead.class, s.fetch("main", TaskListener.NULL, null).getHead());
        SCMRevision tag = s.fetch("v1", TaskListener.NULL, null);
        assertInstanceOf(NipaTagSCMHead.class, tag.getHead());
        assertNull(s.fetch("nope", TaskListener.NULL, null));
        assertNull(s.fetch("MR-9", TaskListener.NULL, null));
        assertNull(s.fetch("MR-77", TaskListener.NULL, null));
        assertEquals(Set.of("main", "feature", "dev", "empty", "v1", "broken", "MR-3", "MR-4"),
                s.fetchRevisions(TaskListener.NULL, null));
    }

    @Test
    void fileSystemReadsTreeAndBlob() throws Exception {
        NipaSCMSource s = source();
        NipaBranchSCMHead main = new NipaBranchSCMHead("main");
        try (SCMFileSystem fs = SCMFileSystem.of(s, main)) {
            assertNotNull(fs);
            assertEquals(0L, fs.lastModified());
            assertTrue(fs.getRoot().isDirectory());
            assertTrue(fs.child("Jenkinsfile").isFile());
            assertEquals("echo 'main'", fs.child("Jenkinsfile").contentAsString());
            assertTrue(fs.child("src").isDirectory());
            assertEquals(SCMFile.Type.OTHER, fs.child("lib").getType());
            assertFalse(fs.child("missing").exists());
            assertEquals("int main;", fs.child("src/a.c").contentAsString());
            assertTrue(fs.child("src/a.c").isFile());
            assertFalse(fs.child("nope/x").exists(), "a directory that is not there");
            List<String> names = new ArrayList<>();
            for (SCMFile f : fs.getRoot().children()) {
                names.add(f.getName() + ":" + f.getType());
            }
            assertEquals(List.of("Jenkinsfile:REGULAR_FILE", "src:DIRECTORY", "lib:OTHER"), names);
            assertFalse(fs.child("nope").children().iterator().hasNext());
            assertEquals(0L, fs.child("Jenkinsfile").lastModified());
            assertThrows(FileNotFoundException.class, () -> fs.child("missing").contentAsString());
        }
        assertNull(SCMFileSystem.of(s, new NipaBranchSCMHead("nope")), "no revision, no file system");
        assertTrue(SCMFileSystem.supports(s));
        assertTrue(SCMFileSystem.supports(s.getDescriptor()));
    }

    @Test
    void fileSystemSurfacesServerErrors() throws Exception {
        nipa.on("GET " + P + "/tree?rev=c1", 403, "{\"error\":\"missing scope contents:read\"}");
        nipa.on("GET " + P + "/blob?rev=c1&path=Jenkinsfile", 500, "{\"error\":\"boom\"}");
        SCMFileSystem fs = SCMFileSystem.of(source(), new NipaBranchSCMHead("main"));
        NipaApiException e = assertThrows(NipaApiException.class, () -> fs.child("Jenkinsfile").getType());
        assertTrue(e.getMessage().contains("contents:read"), e.getMessage());
        assertThrows(NipaApiException.class, () -> fs.child("Jenkinsfile").contentAsString());
    }

    @Test
    void probeStatsAtTheRevision() throws Exception {
        NipaSCMSource s = source();
        assertTrue(s.canProbe());
        NipaBranchSCMHead main = new NipaBranchSCMHead("main");
        try (var probe = s.newProbe(main, new NipaSCMRevision(main, "c1"))) {
            assertEquals("main", probe.name());
            assertEquals(0L, probe.lastModified());
            assertEquals(SCMFile.Type.REGULAR_FILE, probe.stat("Jenkinsfile").getType());
            assertFalse(probe.exists("nope"));
        }
        try (var probe = s.newProbe(main, null)) {
            assertTrue(probe.exists("Jenkinsfile"), "revision resolved over REST");
        }
        try (var probe = s.newProbe(new NipaBranchSCMHead("nope"), null)) {
            assertEquals(SCMProbeStat.fromType(SCMFile.Type.NONEXISTENT).getType(), probe.stat("Jenkinsfile").getType());
        }
    }

    @Test
    void buildsAnScmPerHeadType() throws Exception {
        NipaSCMSource s = source();
        s.setServer("nipa");
        NipaBranchSCMHead main = new NipaBranchSCMHead("main");
        NipaSCM branch = (NipaSCM) s.build(main, new NipaSCMRevision(main, "c1"));
        assertEquals("main", branch.getBranch());
        assertEquals("c1", branch.getCommit());
        assertEquals("nipa nipa:acme/game main", branch.getKey());
        assertEquals("c1", branch.environment().get("NIPA_HEAD_COMMIT"));
        assertEquals("", branch.environment().get("NIPA_MR_NUMBER"));

        NipaMergeRequestSCMHead mrHead = new NipaMergeRequestSCMHead(3, "feature", "main", "t");
        NipaSCM mr = (NipaSCM) s.build(mrHead, new NipaSCMRevision(mrHead, "c2"));
        Map<String, String> env = mr.environment();
        assertEquals("nipa", env.get("NIPA_SERVER"));
        assertEquals("3", env.get("NIPA_MR_NUMBER"));
        assertEquals("feature", env.get("NIPA_BRANCH"));
        assertEquals("feature", env.get("NIPA_MR_SOURCE"));
        assertEquals("main", env.get("NIPA_MR_TARGET"));
        assertEquals("c2", env.get("NIPA_HEAD_COMMIT"));
        assertEquals("nipa nipa:acme/game MR-3", mr.getKey());
        assertEquals(mrHead, mr.head());

        NipaTagSCMHead tagHead = new NipaTagSCMHead("v1", 5);
        NipaSCM tag = (NipaSCM) s.build(tagHead, null);
        assertEquals("v1", tag.environment().get("NIPA_TAG"));
        assertEquals("", tag.environment().get("NIPA_BRANCH"));
        assertEquals("nipa nipa:acme/game tag v1", tag.getKey());
        assertEquals("c1", tag.resolveCommit());
        assertEquals("v1", tag.head().getName());

        NipaSCM head = (NipaSCM) source().build(main, null);
        assertEquals("c1", head.resolveCommit());
        assertEquals("nipa acme/game main", head.getKey());
        assertNull(new NipaSCM("acme", "game").resolveCommit());
        NipaSCM goneTag = new NipaSCM("acme", "game");
        goneTag.setTag("nope");
        assertNull(goneTag.resolveCommit());

        assertFalse(head.supportsPolling());
        assertFalse(head.requiresWorkspaceForPolling());
        assertInstanceOf(NipaChangeLogParser.class, head.createChangeLogParser());
        assertEquals(SCMRevisionState.NONE, head.calcRevisionsFromBuild(null, null, null, TaskListener.NULL));
        assertEquals(PollingResult.NO_CHANGES,
                head.compareRemoteRevisionWith(null, null, null, TaskListener.NULL, SCMRevisionState.NONE));
        assertFalse(head.getDescriptor().isApplicable((hudson.model.Job) null));
        assertEquals("Nipa", head.getDescriptor().getDisplayName());

        // an unknown server id: NIPA_SERVER keeps the configured value
        NipaSCM other = new NipaSCM("acme", "game");
        other.setServer("elsewhere");
        assertEquals("elsewhere", other.environment().get("NIPA_SERVER"));
        other.setMergeRequest(-1);
        assertEquals(0, other.getMergeRequest());
    }

    @Test
    void fileSystemFromScm() throws Exception {
        var owner = j.createFreeStyleProject();
        NipaSCM scm = new NipaSCM("acme", "game");
        scm.setBranch("main");
        try (SCMFileSystem fs = SCMFileSystem.of(owner, scm)) {
            assertEquals("echo 'main'", fs.child("Jenkinsfile").contentAsString());
        }
        NipaBranchSCMHead main = new NipaBranchSCMHead("main");
        try (SCMFileSystem fs = SCMFileSystem.of(owner, scm, new NipaSCMRevision(main, "c1"))) {
            assertTrue(fs.child("Jenkinsfile").isFile());
        }
        NipaSCM gone = new NipaSCM("acme", "game");
        gone.setBranch("nope");
        assertNull(SCMFileSystem.of(owner, gone));
        assertTrue(SCMFileSystem.supports(scm));
        assertTrue(SCMFileSystem.supports(scm.getDescriptor()));
    }

    @Test
    void unconfiguredProjectFailsIndexing() {
        NipaSCMSource s = new NipaSCMSource("acme", "other");
        AbortException e = assertThrows(AbortException.class,
                () -> s.fetch(SCMHeadObserver.collect(), TaskListener.NULL));
        assertTrue(e.getMessage().contains("no Nipa project acme/other is configured"), e.getMessage());
    }

    @Test
    void categoriesFollowTheTraits() {
        NipaSCMSource def = source();
        Set<String> names = new TreeSet<>();
        for (SCMHeadCategory c : def.getCategories()) {
            names.add(c.getDisplayName().toString());
        }
        assertEquals(Set.of("Branches", "Merge Requests"), names);
        boolean tags = false;
        for (SCMHeadCategory c : source(new NipaTagDiscoveryTrait()).getCategories()) {
            tags |= c instanceof TagSCMHeadCategory;
            assertFalse(c instanceof ChangeRequestSCMHeadCategory);
        }
        assertTrue(tags);
    }

    @Test
    void readResolveRestoresDefaultTraits() throws Exception {
        NipaSCMSource s = new NipaSCMSource("acme", "game");
        s.setTraits(null);
        assertTrue(s.getTraits().isEmpty());
        java.lang.reflect.Field f = NipaSCMSource.class.getDeclaredField("traits");
        f.setAccessible(true);
        f.set(s, null);
        assertTrue(s.getTraits().isEmpty());
        s.readResolve();
        assertEquals(3, s.getTraits().size());
    }

    @Test
    void descriptorFormsAndChecks() throws Exception {
        NipaSCMSource.DescriptorImpl d = j.jenkins.getDescriptorByType(NipaSCMSource.DescriptorImpl.class);
        assertEquals("Nipa", d.getDisplayName());
        assertEquals(3, d.getTraitsDefaults().size());
        var lists = d.getTraitsDescriptorLists();
        assertEquals("Within project", lists.get(0).getName());
        assertTrue(lists.get(0).stream().anyMatch(x -> x instanceof NipaBranchDiscoveryTrait.DescriptorImpl));
        assertTrue(lists.stream().flatMap(List::stream)
                .anyMatch(x -> x instanceof RegexSCMHeadFilterTrait.DescriptorImpl), "built-in filters are offered");

        var item = j.createFreeStyleProject("not-an-owner");
        ListBoxModel servers = d.doFillServerItems(item);
        assertEquals(List.of("", "nipa"), servers.stream().map(o -> o.value).toList());
        assertTrue(d.doFillServerItems(null).isEmpty());
        assertEquals(List.of("acme"), d.doFillOrgItems(item, "").stream().map(o -> o.value).toList());
        assertEquals(List.of("game"), d.doFillProjectItems(item, "nipa", "acme").stream().map(o -> o.value).toList());
        assertTrue(d.doFillProjectItems(item, "nipa", "").isEmpty());
        assertTrue(d.doFillOrgItems(null, "").isEmpty());
        assertTrue(d.doFillProjectItems(null, "", "acme").isEmpty());
        assertEquals(FormValidation.Kind.ERROR, d.doCheckOrg(item, " ").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckOrg(item, "acme").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckOrg(null, "").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckProject(item, "", "acme", "").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckProject(item, "game", "acme", "nipa").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckProject(null, "", "", "").kind);
    }

    @Test
    void checkSourceMessages() throws Exception {
        assertEquals(FormValidation.Kind.OK, NipaSCMSource.DescriptorImpl.checkSource(null, null, "game").kind);
        assertEquals(FormValidation.Kind.OK, NipaSCMSource.DescriptorImpl.checkSource("nipa", "acme", "game").kind);
        assertEquals(FormValidation.Kind.ERROR, NipaSCMSource.DescriptorImpl.checkSource(null, "acme", "nope").kind);
        TestSupport.addSecret("t2", "nipa_st_2");
        NipaServer a = new NipaServer("a", nipa.url());
        a.setProjects(List.of(TestSupport.project("acme", "game", "t2", null), TestSupport.project("acme", "notoken", null, "hook")));
        NipaServer b = new NipaServer("b", nipa.url());
        b.setProjects(List.of(TestSupport.project("acme", "game", "t2", "hook")));
        NipaGlobalConfiguration.get().setServers(List.of(a, b));
        FormValidation several = NipaSCMSource.DescriptorImpl.checkSource(null, "acme", "game");
        assertEquals(FormValidation.Kind.ERROR, several.kind);
        assertTrue(several.getMessage().contains("several"), several.getMessage());
        FormValidation noSecret = NipaSCMSource.DescriptorImpl.checkSource("a", "acme", "game");
        assertEquals(FormValidation.Kind.WARNING, noSecret.kind);
        assertEquals(FormValidation.Kind.ERROR, NipaSCMSource.DescriptorImpl.checkSource("a", "acme", "notoken").kind);
    }

    @Test
    void eventTypes() throws Exception {
        assertEquals(SCMEvent.Type.UPDATED, type(push(false, false)));
        assertEquals(SCMEvent.Type.CREATED, type(push(true, false)));
        assertEquals(SCMEvent.Type.REMOVED, type(push(false, true)));
        assertEquals(SCMEvent.Type.CREATED, type(TestSupport.envelope("branch.created",
                "\"branch\":{\"id\":\"b1\",\"name\":\"x\",\"commit_id\":\"c\",\"default\":false}")));
        assertEquals(SCMEvent.Type.REMOVED, type(TestSupport.envelope("branch.deleted", "\"branch\":{\"name\":\"x\"}")));
        assertNull(type(TestSupport.envelope("branch.deleted", "")));
        assertNull(type(TestSupport.envelope("branch.renamed", "\"branch\":{\"name\":\"x\"}")));
        assertEquals(SCMEvent.Type.CREATED, type(tag("tag.created")));
        assertEquals(SCMEvent.Type.REMOVED, type(tag("tag.deleted")));
        assertNull(type(tag("tag.updated")));
        assertNull(type(TestSupport.envelope("tag.created", "")));
        assertEquals(SCMEvent.Type.CREATED, type(mr("mr.created")));
        assertEquals(SCMEvent.Type.CREATED, type(mr("mr.reopened")));
        assertEquals(SCMEvent.Type.UPDATED, type(mr("mr.synchronized")));
        assertEquals(SCMEvent.Type.UPDATED, type(mr("mr.ready_for_review")));
        assertEquals(SCMEvent.Type.REMOVED, type(mr("mr.closed")));
        assertEquals(SCMEvent.Type.REMOVED, type(mr("mr.merged")));
        assertNull(type(mr("mr.check_reported")));
        assertNull(type(mr("mr.updated")));
        assertNull(type(TestSupport.envelope("mr.created", "")));
        assertNull(type(TestSupport.envelope("ping", "")));
        assertNull(type(TestSupport.envelope("lock.release_requested", "")));
    }

    @Test
    void eventsMatchSourcesOfTheSameProject() throws Exception {
        WebhookPayload p = WebhookPayload.parse(TestSupport.bytes(mr("mr.closed")));
        NipaSCMHeadEvent e = new NipaSCMHeadEvent(SCMEvent.Type.REMOVED, p, "nipa", "test");
        assertEquals("nipa", e.getServerId());
        assertEquals("game", e.getSourceName());
        assertEquals("Nipa mr.closed on MR-3 (acme/game)", e.description());
        assertFalse(e.isMatch(new NipaSCM("acme", "game")));
        assertFalse(e.isMatch((jenkins.scm.api.SCMNavigator) null));
        NipaSCMSource any = source();
        NipaSCMSource same = source();
        same.setServer("nipa");
        NipaSCMSource otherServer = source();
        otherServer.setServer("other");
        assertTrue(e.isMatch(any));
        assertTrue(e.isMatch(same));
        assertFalse(e.isMatch(otherServer));
        assertFalse(e.isMatch(new NipaSCMSource("acme", "tools")));
        assertTrue(e.heads(otherServer).isEmpty());
        Map<SCMHead, SCMRevision> heads = e.heads(any);
        assertEquals(Set.of(new NipaMergeRequestSCMHead(3, "feature", "main", null), new NipaBranchSCMHead("feature")),
                heads.keySet());
        assertTrue(heads.values().stream().allMatch(java.util.Objects::isNull), "revisions are re-read over REST");

        NipaSCMHeadEvent tagEvent = new NipaSCMHeadEvent(SCMEvent.Type.CREATED,
                WebhookPayload.parse(TestSupport.bytes(tag("tag.created"))), "nipa", null);
        assertEquals(Set.of(new NipaTagSCMHead("v2", 0)), tagEvent.heads(any).keySet());
        assertEquals("Nipa tag.created on tag v2 (acme/game)", tagEvent.description());
        NipaSCMHeadEvent pushEvent = new NipaSCMHeadEvent(SCMEvent.Type.UPDATED,
                WebhookPayload.parse(TestSupport.bytes(push(false, false))), "nipa", null);
        assertEquals(Set.of(new NipaBranchSCMHead("main")), pushEvent.heads(any).keySet());

        // no Multibranch project is configured: nothing fires
        assertFalse(NipaSCMHeadEvent.fireIfWanted("nipa", p, null));
        assertFalse(NipaSCMHeadEvent.fireIfWanted("nipa",
                WebhookPayload.parse(TestSupport.bytes(TestSupport.envelope("ping", ""))), null));
    }

    static String push(boolean created, boolean deleted) {
        return TestSupport.envelope("push", "\"changes\":[{\"branch\":\"main\",\"created\":" + created
                + ",\"deleted\":" + deleted + ",\"before\":\"c0\",\"after\":\"c1\",\"files\":[]}]");
    }

    static String tag(String event) {
        return TestSupport.envelope(event, "\"tag\":{\"id\":\"t1\",\"name\":\"v2\",\"commit_id\":\"c2\"}");
    }

    static String mr(String event) {
        return TestSupport.envelope(event, "\"merge_request\":{\"id\":\"m1\",\"number\":3,\"state\":\"open\","
                + "\"source_branch\":\"feature\",\"target_branch\":\"main\"}");
    }

    private static SCMEvent.Type type(String body) throws Exception {
        return NipaSCMHeadEvent.typeOf(WebhookPayload.parse(TestSupport.bytes(body)));
    }
}
