package io.nipalab.jenkins.nipa;

import static io.nipalab.jenkins.nipa.NipaSCMSourceTest.P;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import com.fasterxml.jackson.databind.JsonNode;
import hudson.Functions;
import hudson.model.Result;
import hudson.tools.ToolProperty;
import java.io.ByteArrayInputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;
import jenkins.branch.BranchSource;
import jenkins.model.Jenkins;
import jenkins.model.JenkinsLocationConfiguration;
import jenkins.scm.api.trait.SCMSourceTrait;
import org.jenkinsci.plugins.workflow.job.WorkflowJob;
import org.jenkinsci.plugins.workflow.job.WorkflowRun;
import org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.jvnet.hudson.test.JenkinsRule;
import org.jvnet.hudson.test.junit.jupiter.WithJenkins;

/** Automatic merge request checks of Multibranch {@code MR-<n>} jobs ({@link NipaAutoChecks}). */
@WithJenkins
class NipaAutoChecksTest {
    private static final String CHECKS = P + "/merge-requests/3/checks";
    private static final String OK = "{\"id\":\"k1\",\"name\":\"jenkins\",\"state\":\"pending\"}";

    private JenkinsRule j;
    private FakeNipa nipa;

    @BeforeEach
    void setUp(JenkinsRule rule) throws Exception {
        assumeTrue(!Functions.isWindows(), "the fake nipa CLI is a shell script");
        j = rule;
        j.jenkins.setQuietPeriod(0);
        nipa = new FakeNipa();
        TestSupport.configureServer(nipa.url());
        NipaSCMSourceTest.project(nipa);
        nipa.on("POST " + CHECKS, 200, OK);
        FakeCli cli = new FakeCli(j.jenkins.getRootDir());
        Jenkins.get().getDescriptorByType(NipaInstallation.DescriptorImpl.class)
                .setInstallations(new NipaInstallation("fake", cli.dir.toString(), List.<ToolProperty<?>>of()));
    }

    @AfterEach
    void tearDown() {
        if (nipa != null) {
            nipa.close();
        }
    }

    private void jenkinsfile(String script) {
        nipa.on("GET " + P + "/blob?rev=c1&path=Jenkinsfile", 200, script);
        nipa.on("GET " + P + "/blob?rev=c2&path=Jenkinsfile", 200, script);
    }

    private WorkflowMultiBranchProject indexed(NipaSCMSource source) throws Exception {
        WorkflowMultiBranchProject mp = j.createProject(WorkflowMultiBranchProject.class, "game");
        mp.getSourcesList().add(new BranchSource(source));
        return index(mp);
    }

    private WorkflowMultiBranchProject index(WorkflowMultiBranchProject mp) throws Exception {
        mp.scheduleBuild2(0).getFuture().get();
        j.waitUntilNoActivity();
        return mp;
    }

    private static NipaSCMSource source(SCMSourceTrait... traits) {
        NipaSCMSource s = new NipaSCMSource("acme", "game");
        if (traits.length > 0) {
            s.setTraits(List.of(traits));
        }
        return s;
    }

    /** The bodies POSTed to MR !3's checks, in order. */
    private List<JsonNode> checks() throws Exception {
        List<JsonNode> out = new ArrayList<>();
        for (FakeNipa.Request r : nipa.requests) {
            if (r.method().equals("POST") && r.target().equals(CHECKS)) {
                out.add(NipaApiClient.MAPPER.readTree(r.body()));
            }
        }
        return out;
    }

    private static List<String> states(List<JsonNode> checks) {
        return checks.stream().map(c -> c.get("name").asText() + "=" + c.get("state").asText()).toList();
    }

    @Test
    void reportsPendingThenSuccessWithoutNipaReportCheck() throws Exception {
        jenkinsfile("node { checkout scm; echo 'built' }");
        WorkflowMultiBranchProject mp = indexed(source());
        WorkflowRun run = mp.getItem("MR-3").getLastBuild();
        j.assertBuildStatusSuccess(run);
        List<JsonNode> checks = checks();
        assertEquals(List.of("jenkins=pending", "jenkins=success"), states(checks));
        for (JsonNode c : checks) {
            assertEquals("c2", c.get("head_commit_id").asText());
            assertEquals(j.getURL() + "job/game/job/MR-3/1/", c.get("details_url").asText());
        }
        j.assertLogContains("Nipa: reported check 'jenkins' = pending on acme/game !3 at c2", run);
        j.assertLogContains("Nipa: reported check 'jenkins' = success on acme/game !3 at c2", run);
        // branch jobs report nothing; every request carries the token
        j.assertLogNotContains("reported check", mp.getItem("main").getLastBuild());
        assertTrue(nipa.requests.stream().filter(r -> r.method().equals("POST"))
                .allMatch(r -> ("Bearer " + TestSupport.TOKEN).equals(r.authorization())));
        j.assertLogNotContains(TestSupport.TOKEN, run);
    }

    @Test
    void failingAndUnstableBuildsReportFailed() throws Exception {
        jenkinsfile("node { checkout scm; unstable 'flaky' }");
        WorkflowMultiBranchProject mp = indexed(source());
        j.assertBuildStatus(Result.UNSTABLE, mp.getItem("MR-3").getLastBuild());
        assertEquals(List.of("jenkins=pending", "jenkins=failed"), states(checks()));

        nipa.requests.clear();
        jenkinsfile("node { error 'boom' }");
        WorkflowJob mr = mp.getItem("MR-3");
        WorkflowRun failed = j.assertBuildStatus(Result.FAILURE, mr.scheduleBuild2(0));
        // a manual build has no revision yet when it starts: the head is resolved over REST
        assertEquals(List.of("jenkins=pending", "jenkins=failed"), states(checks()));
        j.assertLogContains("Nipa: reported check 'jenkins' = failed on acme/game !3 at c2", failed);
    }

    @Test
    void resultMapping() {
        assertEquals("success", NipaAutoChecks.state(Result.SUCCESS));
        assertEquals("failed", NipaAutoChecks.state(Result.UNSTABLE));
        assertEquals("failed", NipaAutoChecks.state(Result.FAILURE));
        assertEquals("failed", NipaAutoChecks.state(Result.ABORTED));
        assertEquals("failed", NipaAutoChecks.state(Result.NOT_BUILT));
        assertEquals("failed", NipaAutoChecks.state(null));
    }

    @Test
    void traitRenamesTheCheck() throws Exception {
        jenkinsfile("node { echo 'built' }");
        NipaReportChecksTrait trait = new NipaReportChecksTrait();
        trait.setCheckName("ci/jenkins");
        indexed(source(new NipaMergeRequestDiscoveryTrait(), trait));
        assertEquals(List.of("ci/jenkins=pending", "ci/jenkins=success"), states(checks()));
        trait.setCheckName("  ");
        assertEquals("jenkins", trait.getCheckName());
    }

    @Test
    void removingTheTraitTurnsChecksOff() throws Exception {
        jenkinsfile("node { echo 'built' }");
        WorkflowMultiBranchProject mp = indexed(source(new NipaMergeRequestDiscoveryTrait()));
        j.assertBuildStatusSuccess(mp.getItem("MR-3").getLastBuild());
        assertTrue(checks().isEmpty());

        // the choice survives a reload of the saved configuration
        NipaSCMSource reloaded = (NipaSCMSource) Jenkins.XSTREAM2.fromXML(Jenkins.XSTREAM2.toXML(mp.getSCMSources().get(0)));
        assertNull(reloaded.reportChecksTrait());
    }

    @Test
    void sourcesSavedBeforeAutomaticChecksReportToo() throws Exception {
        jenkinsfile("node { echo 'built' }");
        WorkflowMultiBranchProject mp = j.createProject(WorkflowMultiBranchProject.class, "old");
        mp.getSourcesList().add(new BranchSource(source(
                new NipaBranchDiscoveryTrait(NipaBranchDiscoveryTrait.EXCLUDE_MR_BRANCHES),
                new NipaMergeRequestDiscoveryTrait())));
        String xml = mp.getConfigFile().asString();
        assertTrue(xml.contains("<traitsVersion>1</traitsVersion>"), xml);
        // what a phase 3 plugin wrote: no traitsVersion, no nipaReportChecks trait
        String phase3 = xml.replace("<traitsVersion>1</traitsVersion>", "");
        WorkflowMultiBranchProject migrated = (WorkflowMultiBranchProject) j.jenkins.createProjectFromXML(
                "game", new ByteArrayInputStream(phase3.getBytes(StandardCharsets.UTF_8)));
        NipaSCMSource s = assertInstanceOf(NipaSCMSource.class, migrated.getSCMSources().get(0));
        assertNotNull(s.reportChecksTrait());
        assertEquals("jenkins", s.reportChecksTrait().getCheckName());
        assertEquals(3, s.getTraits().size());

        index(migrated);
        j.assertBuildStatusSuccess(migrated.getItem("MR-3").getLastBuild());
        assertEquals(List.of("jenkins=pending", "jenkins=success"), states(checks()));

        // once saved, a later removal is not undone on the next load
        s.setTraits(List.of(new NipaMergeRequestDiscoveryTrait()));
        migrated.save();
        WorkflowMultiBranchProject again = (WorkflowMultiBranchProject) j.jenkins.createProjectFromXML(
                "again", new ByteArrayInputStream(migrated.getConfigFile().asString().getBytes(StandardCharsets.UTF_8)));
        assertNull(((NipaSCMSource) again.getSCMSources().get(0)).reportChecksTrait());
    }

    @Test
    void sameNameManualCallWinsOverTheFinalReport() throws Exception {
        jenkinsfile("node { nipaReportCheck state: 'success' }\nerror 'after the manual report'");
        WorkflowMultiBranchProject mp = indexed(source());
        WorkflowRun run = mp.getItem("MR-3").getLastBuild();
        j.assertBuildStatus(Result.FAILURE, run);
        assertEquals(List.of("jenkins=pending", "jenkins=success"), states(checks()));
        j.assertLogContains("not reporting check 'jenkins' automatically: the build reported it with nipaReportCheck", run);
        NipaReportedChecksAction a = run.getAction(NipaReportedChecksAction.class);
        assertEquals(java.util.Set.of("jenkins"), a.getNames());
    }

    @Test
    void aFailedManualReportDoesNotSuppressTheFinalReport() throws Exception {
        // the manual POST fails (500): the step fails the build, the automatic report says failed
        jenkinsfile("node { nipaReportCheck state: 'success', detailsUrl: 'manual' }");
        nipa.onBody("POST " + CHECKS, "\"details_url\":\"manual\"", 500, "{\"error\":\"database is down\"}");
        WorkflowMultiBranchProject mp = indexed(source());
        WorkflowRun run = mp.getItem("MR-3").getLastBuild();
        j.assertBuildStatus(Result.FAILURE, run);
        assertEquals(List.of("jenkins=pending", "jenkins=success", "jenkins=failed"), states(checks()));
        j.assertLogContains("Nipa: reported check 'jenkins' = failed on acme/game !3 at c2", run);
        assertNull(run.getAction(NipaReportedChecksAction.class));
    }

    @Test
    void aManualReportRejectedAsHeadMovedStillWins() throws Exception {
        // 409: the Jenkinsfile handled its check (the head moved), the automatic report stays out of it
        jenkinsfile("node { nipaReportCheck state: 'success', detailsUrl: 'manual' }");
        nipa.onBody("POST " + CHECKS, "\"details_url\":\"manual\"", 409, "{\"error\":\"head moved\"}");
        WorkflowMultiBranchProject mp = indexed(source());
        WorkflowRun run = j.assertBuildStatusSuccess(mp.getItem("MR-3").getLastBuild());
        assertEquals(List.of("jenkins=pending", "jenkins=success"), states(checks()));
        j.assertLogContains("not reporting check 'jenkins' automatically", run);
    }

    @Test
    void differentNameDoesNotSuppressTheFinalReport() throws Exception {
        jenkinsfile("node { nipaReportCheck name: 'lint', state: 'success' }");
        WorkflowMultiBranchProject mp = indexed(source());
        j.assertBuildStatusSuccess(mp.getItem("MR-3").getLastBuild());
        assertEquals(List.of("jenkins=pending", "lint=success", "jenkins=success"), states(checks()));
    }

    @Test
    void conflictsAndServerErrorsNeverFailTheBuild() throws Exception {
        jenkinsfile("node { echo 'built' }");
        nipa.on("POST " + CHECKS, 409, "{\"error\":\"head commit is not the merge request head\"}");
        WorkflowMultiBranchProject mp = indexed(source());
        WorkflowJob mr = mp.getItem("MR-3");
        WorkflowRun run = j.assertBuildStatusSuccess(mr.getLastBuild());
        j.assertLogContains("Nipa: check 'jenkins' = pending on acme/game !3 not reported: skipped, MR head moved past c2", run);
        j.assertLogContains("Nipa: check 'jenkins' = success on acme/game !3 not reported: skipped, MR head moved past c2", run);

        nipa.on("POST " + CHECKS, 500, "{\"error\":\"database is down\"}");
        run = j.buildAndAssertSuccess(mr);
        j.assertLogContains("Nipa: check 'jenkins' = success on acme/game !3 not reported:", run);
        j.assertLogContains("database is down", run);
        j.assertLogNotContains(TestSupport.TOKEN, run);
    }

    @Test
    void unresolvableHeadIsLoggedNotReported() throws Exception {
        jenkinsfile("node { echo 'built' }");
        WorkflowMultiBranchProject mp = indexed(source());
        nipa.requests.clear();
        // a manual build while Nipa cannot answer: nothing is reported, both attempts are logged
        nipa.on("GET " + P + "/merge-requests/3", 500, "{\"error\":\"unavailable\"}");
        WorkflowRun run = j.assertBuildStatus(Result.FAILURE, mp.getItem("MR-3").scheduleBuild2(0));
        j.assertLogContains("Nipa: check 'jenkins' = pending on acme/game !3 not reported: cannot resolve the merge"
                + " request head", run);
        j.assertLogContains("Nipa: check 'jenkins' = final on acme/game !3 not reported: the build has no Nipa revision",
                run);
        assertTrue(checks().isEmpty());
    }

    @Test
    void withoutJenkinsUrlTheDetailsLinkIsLeftOut() throws Exception {
        jenkinsfile("node { echo 'built' }");
        JenkinsLocationConfiguration.get().setUrl(null);
        WorkflowMultiBranchProject mp = indexed(source());
        j.assertBuildStatusSuccess(mp.getItem("MR-3").getLastBuild());
        List<JsonNode> checks = checks();
        assertEquals(2, checks.size());
        for (JsonNode c : checks) {
            assertFalse(c.has("details_url"), c.toString());
        }
    }

    @Test
    void reportedChecksAction() {
        NipaReportedChecksAction a = new NipaReportedChecksAction();
        a.add("x");
        assertTrue(a.contains("x"));
        assertFalse(a.contains("y"));
        assertNull(a.getIconFileName());
    }
}
