package io.nipalab.jenkins.nipa;

import static io.nipalab.jenkins.nipa.NipaSCMSourceTest.P;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import hudson.Functions;
import hudson.tools.ToolProperty;
import java.util.List;
import java.util.function.BooleanSupplier;
import jenkins.branch.Branch;
import jenkins.branch.BranchSource;
import jenkins.model.Jenkins;
import jenkins.scm.api.SCMSource;
import jenkins.scm.impl.trait.RegexSCMHeadFilterTrait;
import org.jenkinsci.plugins.workflow.job.WorkflowJob;
import org.jenkinsci.plugins.workflow.job.WorkflowRun;
import org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.jvnet.hudson.test.JenkinsRule;
import org.jvnet.hudson.test.junit.jupiter.WithJenkins;

@WithJenkins
class NipaMultibranchTest {
    private static final String JENKINSFILE = "node {\n"
            + "  def v = checkout scm\n"
            + "  echo \"scm=${v.NIPA_HEAD_COMMIT} branch=${env.NIPA_BRANCH} tag=${env.NIPA_TAG} mr=${env.NIPA_MR_NUMBER}"
            + " target=${env.NIPA_MR_TARGET} head=${env.NIPA_HEAD_COMMIT} co=${env.NIPA_CHECKOUT_COMMIT}\"\n"
            + "  if (env.NIPA_MR_NUMBER) { nipaReportCheck state: 'success' }\n"
            + "}\n";

    private JenkinsRule j;
    private FakeNipa nipa;
    private FakeCli cli;
    private String url;

    @BeforeEach
    void setUp(JenkinsRule rule) throws Exception {
        assumeTrue(!Functions.isWindows(), "the fake nipa CLI is a shell script");
        j = rule;
        j.jenkins.setQuietPeriod(0);
        nipa = new FakeNipa();
        TestSupport.configureServer(nipa.url());
        url = nipa.url() + "/acme/game";
        NipaSCMSourceTest.project(nipa);
        nipa.on("GET " + P + "/blob?rev=c1&path=Jenkinsfile", 200, JENKINSFILE);
        nipa.on("GET " + P + "/blob?rev=c2&path=Jenkinsfile", 200, JENKINSFILE);
        nipa.on("POST " + P + "/merge-requests/3/checks", 200, "{\"id\":\"k1\",\"name\":\"jenkins\",\"state\":\"success\"}");
        cli = new FakeCli(j.jenkins.getRootDir());
        Jenkins.get().getDescriptorByType(NipaInstallation.DescriptorImpl.class)
                .setInstallations(new NipaInstallation("fake", cli.dir.toString(), List.<ToolProperty<?>>of()));
    }

    @AfterEach
    void tearDown() {
        if (nipa != null) {
            nipa.close();
        }
    }

    private WorkflowMultiBranchProject indexed(NipaSCMSource source) throws Exception {
        WorkflowMultiBranchProject mp = j.createProject(WorkflowMultiBranchProject.class, "game");
        mp.getSourcesList().add(new BranchSource(source));
        mp.scheduleBuild2(0).getFuture().get();
        j.waitUntilNoActivity();
        return mp;
    }

    private static void await(String what, BooleanSupplier condition) throws InterruptedException {
        long deadline = System.currentTimeMillis() + 60_000;
        while (!condition.getAsBoolean()) {
            if (System.currentTimeMillis() > deadline) {
                throw new AssertionError("timed out waiting for " + what);
            }
            Thread.sleep(100);
        }
    }

    private TestSupport.Reply send(String payload, String delivery) throws Exception {
        byte[] body = TestSupport.bytes(payload);
        return TestSupport.post(j, "", body, WebhookSignature.sign(body, TestSupport.SECRET), delivery);
    }

    @Test
    void indexesBranchMergeRequestAndTagJobsAndBuildsFromALightweightJenkinsfile() throws Exception {
        NipaSCMSource source = new NipaSCMSource("acme", "game");
        source.setTraits(List.of(new NipaBranchDiscoveryTrait(NipaBranchDiscoveryTrait.EXCLUDE_MR_BRANCHES),
                new NipaMergeRequestDiscoveryTrait(), new NipaTagDiscoveryTrait()));
        WorkflowMultiBranchProject mp = indexed(source);

        assertNull(mp.getItem("dev"), "dev has no Jenkinsfile");
        assertNull(mp.getItem("feature"), "feature is built as MR-3");
        WorkflowJob main = mp.getItem("main");
        WorkflowJob mr = mp.getItem("MR-3");
        WorkflowJob tag = mp.getItem("v1");
        assertNotNull(main);
        assertNotNull(mr);
        assertNotNull(tag);

        WorkflowRun mainRun = main.getLastBuild();
        j.assertBuildStatusSuccess(mainRun);
        j.assertLogContains("Obtained Jenkinsfile from c1", mainRun);
        j.assertLogContains("scm=c1 branch=main tag= mr= target= head=c1 co=c1", mainRun);
        assertTrue(nipa.requests.stream().anyMatch(r -> r.target().equals(P + "/blob?rev=c1&path=Jenkinsfile")));

        WorkflowRun mrRun = mr.getLastBuild();
        j.assertBuildStatusSuccess(mrRun);
        j.assertLogContains("scm=c2 branch=feature tag= mr=3 target=main head=c2 co=c2", mrRun);
        j.assertLogContains("reported check 'jenkins' = success on acme/game !3 at c2", mrRun);
        assertTrue(nipa.requests.stream().anyMatch(r -> r.method().equals("POST")
                && r.body().contains("\"head_commit_id\":\"c2\"")));
        assertTrue(cli.calls().containsAll(List.of("clone -b main " + url + " .", "clone -b feature " + url + " .",
                "switch --force --commit c1", "switch --force --commit c2")), cli.calls().toString());
        assertTrue(cli.rawLog().contains("token=set"));

        // Branch API never builds discovered tags on its own
        assertNull(tag.getLastBuild());
        cli.reset();
        WorkflowRun tagRun = j.buildAndAssertSuccess(tag);
        j.assertLogContains("scm=c1 branch= tag=v1 mr=", tagRun);
        assertEquals(List.of("clone " + url + " .", "switch --force --tag v1"), cli.calls());
    }

    @Test
    void webhooksFireBranchApiEvents() throws Exception {
        WorkflowMultiBranchProject mp = indexed(new NipaSCMSource("acme", "game"));
        WorkflowJob main = mp.getItem("main");
        WorkflowJob mr = mp.getItem("MR-3");
        assertEquals(1, main.getLastBuild().getNumber());

        // push on main: the event names the branch, the source re-reads the head (c9) over REST
        nipa.on("GET " + P + "/branches", 200, "[{\"name\":\"main\",\"commit_id\":\"c9\"},"
                + "{\"name\":\"feature\",\"commit_id\":\"c2\"},{\"name\":\"dev\",\"commit_id\":\"c3\"}]");
        nipa.on("GET " + P + "/tree?rev=c9", 200,
                "{\"path\":\"\",\"entries\":[{\"name\":\"Jenkinsfile\",\"path\":\"Jenkinsfile\",\"type\":\"file\"}]}");
        nipa.on("GET " + P + "/blob?rev=c9&path=Jenkinsfile", 200, JENKINSFILE);
        nipa.on("GET " + P + "/commits?branch=main&limit=1", 200, "[{\"id\":\"c9\"}]");
        TestSupport.Reply r = send(NipaSCMSourceTest.push(false, false), "d1");
        assertEquals(202, r.status(), r.body());
        assertEquals("accepted for multibranch sources", r.body());
        await("main #2", () -> main.getLastBuild() != null && main.getLastBuild().getNumber() == 2
                && !main.getLastBuild().isBuilding());
        j.waitUntilNoActivity();
        j.assertBuildStatusSuccess(main.getLastBuild());
        j.assertLogContains("scm=c9 branch=main", main.getLastBuild());

        // the MR is closed: MR-3 is removed (dead), its source branch is no longer excluded
        nipa.on("GET " + P + "/merge-requests?limit=100&status=open", 200, "{\"merge_requests\":[]}");
        nipa.on("GET " + P + "/merge-requests/3", 200,
                "{\"number\":3,\"status\":\"closed\",\"source_branch\":\"feature\",\"target_branch\":\"main\"}");
        r = send(NipaSCMSourceTest.mr("mr.closed"), "d2");
        assertEquals(202, r.status(), r.body());
        await("MR-3 dead", () -> mp.getProjectFactory().getBranch(mr) instanceof Branch.Dead);
        j.waitUntilNoActivity();

        // ping and unmapped events fire nothing
        r = send(TestSupport.envelope("mr.check_reported", "\"merge_request\":{\"number\":3,\"source_branch\":\"feature\","
                + "\"target_branch\":\"main\"}"), "d3");
        assertEquals(200, r.status(), r.body());
        assertEquals("no matching jobs", r.body());
    }

    @Test
    void configRoundtripKeepsTheSource() throws Exception {
        WorkflowMultiBranchProject mp = j.createProject(WorkflowMultiBranchProject.class, "game");
        NipaSCMSource source = new NipaSCMSource("acme", "game");
        source.setServer("nipa");
        source.setTraits(List.of(new NipaBranchDiscoveryTrait(NipaBranchDiscoveryTrait.ALL_BRANCHES),
                new NipaTagDiscoveryTrait(), new RegexSCMHeadFilterTrait("main|MR-.*")));
        mp.getSourcesList().add(new BranchSource(source));
        j.configRoundtrip(mp);
        SCMSource after = mp.getSCMSources().get(0);
        NipaSCMSource n = assertInstanceOf(NipaSCMSource.class, after);
        assertEquals("acme", n.getOrg());
        assertEquals("game", n.getProject());
        assertEquals("nipa", n.getServer());
        assertEquals(3, n.getTraits().size());
        assertEquals(NipaBranchDiscoveryTrait.ALL_BRANCHES,
                assertInstanceOf(NipaBranchDiscoveryTrait.class, n.getTraits().get(0)).getStrategyId());
        assertInstanceOf(NipaTagDiscoveryTrait.class, n.getTraits().get(1));
        assertEquals("main|MR-.*", assertInstanceOf(RegexSCMHeadFilterTrait.class, n.getTraits().get(2)).getRegex());
        // the org/project dropdowns keep the saved values
        NipaSCMSource.DescriptorImpl d = j.jenkins.getDescriptorByType(NipaSCMSource.DescriptorImpl.class);
        assertEquals(n, NipaSCMSource.DescriptorImpl.currentSource(mp));
        assertTrue(d.doFillOrgItems(mp, "nipa").stream().anyMatch(o -> o.value.equals("acme")));
    }

    @Test
    void configRoundtripKeepsTheReportChecksTrait() throws Exception {
        WorkflowMultiBranchProject mp = j.createProject(WorkflowMultiBranchProject.class, "game");
        NipaSCMSource source = new NipaSCMSource("acme", "game");
        NipaReportChecksTrait checks = new NipaReportChecksTrait();
        checks.setCheckName("ci/build");
        source.setTraits(List.of(new NipaMergeRequestDiscoveryTrait(), checks));
        mp.getSourcesList().add(new BranchSource(source));
        j.configRoundtrip(mp);
        NipaSCMSource n = assertInstanceOf(NipaSCMSource.class, mp.getSCMSources().get(0));
        assertEquals(2, n.getTraits().size());
        assertEquals("ci/build", n.reportChecksTrait().getCheckName());
        // the default traits shown for a new source include automatic checks
        NipaSCMSource.DescriptorImpl d = j.jenkins.getDescriptorByType(NipaSCMSource.DescriptorImpl.class);
        assertTrue(d.getTraitsDefaults().stream().anyMatch(t -> t instanceof NipaReportChecksTrait));
        NipaReportChecksTrait.DescriptorImpl td = j.jenkins.getDescriptorByType(NipaReportChecksTrait.DescriptorImpl.class);
        assertEquals("Report merge request checks", td.getDisplayName());
        assertEquals(hudson.util.FormValidation.Kind.WARNING, td.doCheckCheckName(" ").kind);
        assertEquals(hudson.util.FormValidation.Kind.OK, td.doCheckCheckName("jenkins").kind);
    }

    @Test
    void scriptedSourceWithDefaults() throws Exception {
        WorkflowMultiBranchProject mp = j.createProject(WorkflowMultiBranchProject.class, "game");
        mp.getSourcesList().add(new BranchSource(new NipaSCMSource("gone", "old")));
        // keeps a saved but unconfigured value in the dropdowns
        NipaSCMSource.DescriptorImpl d = j.jenkins.getDescriptorByType(NipaSCMSource.DescriptorImpl.class);
        assertTrue(d.doFillOrgItems(mp, "").stream().anyMatch(o -> o.name.equals("gone (not configured)")));
        assertTrue(d.doFillProjectItems(mp, "", "gone").stream().anyMatch(o -> o.name.equals("old (not configured)")));
        mp.scheduleBuild2(0).getFuture().get();
        j.waitUntilNoActivity();
        assertTrue(mp.getItems().isEmpty());
        String log = java.nio.file.Files.readString(mp.getComputation().getLogFile().toPath());
        assertTrue(log.contains("no Nipa project gone/old is configured"), log);
    }
}
