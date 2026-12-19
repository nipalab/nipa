package io.nipalab.jenkins.nipa;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import hudson.model.Result;
import java.util.List;
import org.jenkinsci.plugins.workflow.cps.CpsFlowDefinition;
import org.jenkinsci.plugins.workflow.job.WorkflowJob;
import org.jenkinsci.plugins.workflow.job.WorkflowRun;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.jvnet.hudson.test.JenkinsRule;
import org.jvnet.hudson.test.junit.jupiter.WithJenkins;

@WithJenkins
class NipaReportCheckStepTest {
    private static final String CHECKS = "POST /api/v1/orgs/acme/projects/game/merge-requests/3/checks";
    private static final String CHECK_OK = "{\"id\":\"k1\",\"name\":\"jenkins\",\"state\":\"success\"}";

    private JenkinsRule j;
    private FakeNipa nipa;

    @BeforeEach
    void setUp(JenkinsRule rule) throws Exception {
        j = rule;
        nipa = new FakeNipa();
        TestSupport.configureServer(nipa.url());
    }

    @AfterEach
    void tearDown() {
        nipa.close();
    }

    private WorkflowRun run(String script, Result expected) throws Exception {
        WorkflowJob p = j.createProject(WorkflowJob.class);
        p.setDefinition(new CpsFlowDefinition(script, true));
        return j.assertBuildStatus(expected, p.scheduleBuild2(0));
    }

    @Test
    void reportsWithExplicitArguments() throws Exception {
        nipa.on(CHECKS, 200, CHECK_OK);
        WorkflowRun r = run("nipaReportCheck server: 'nipa', org: 'acme', project: 'game', mr: 3, name: 'ci',"
                + " state: 'SUCCESS', headCommit: 'c7', detailsUrl: 'https://ci/1'", Result.SUCCESS);
        j.assertLogContains("reported check 'ci' = success on acme/game !3 at c7", r);
        String body = nipa.requests.get(0).body();
        assertTrue(body.contains("\"head_commit_id\":\"c7\""), body);
        assertTrue(body.contains("\"details_url\":\"https://ci/1\""), body);
        assertTrue(body.contains("\"state\":\"success\""), body);
        assertEquals("Bearer " + TestSupport.TOKEN, nipa.requests.get(0).authorization());
    }

    @Test
    void defaultsComeFromNipaEnvironment() throws Exception {
        nipa.on(CHECKS, 200, CHECK_OK);
        WorkflowRun r = run("withEnv(['NIPA_ORG=acme','NIPA_PROJECT=game','NIPA_MR_NUMBER=3','NIPA_HEAD_COMMIT=c9']) {"
                + " nipaReportCheck state: 'pending' }", Result.SUCCESS);
        j.assertLogContains("reported check 'jenkins' = pending", r);
        String body = nipa.requests.get(0).body();
        assertTrue(body.contains("\"head_commit_id\":\"c9\""), body);
        assertTrue(body.contains("\"details_url\":\"" + j.getURL()), body);
    }

    @Test
    void headMovedIsOnlyAWarning() throws Exception {
        nipa.on(CHECKS, 409, "{\"error\":\"the source branch moved since this check started\"}");
        WorkflowRun r = run("nipaReportCheck org: 'acme', project: 'game', mr: 3, state: 'failed', headCommit: 'old'",
                Result.SUCCESS);
        j.assertLogContains("WARNING: Nipa did not record check 'jenkins'", r);
        j.assertLogContains("moved since this check started", r);
    }

    @Test
    void rejectedTokenFailsTheBuild() throws Exception {
        nipa.on(CHECKS, 401, "{\"error\":\"invalid token\"}");
        WorkflowRun r = run("nipaReportCheck org: 'acme', project: 'game', mr: 3, state: 'success', headCommit: 'c1'",
                Result.FAILURE);
        j.assertLogContains("rejected the service token", r);
        j.assertLogNotContains(TestSupport.TOKEN, r);
    }

    @Test
    void invalidInputsFail() throws Exception {
        j.assertLogContains("state must be pending, success or failed",
                run("nipaReportCheck org: 'acme', project: 'game', mr: 3, state: 'done', headCommit: 'c1'", Result.FAILURE));
        j.assertLogContains("no Nipa server with id 'other'",
                run("nipaReportCheck server: 'other', state: 'success'", Result.FAILURE));
        j.assertLogContains("mr is not set",
                run("nipaReportCheck org: 'acme', project: 'game', state: 'success', headCommit: 'c1'", Result.FAILURE));
        j.assertLogContains("mr is not set",
                run("withEnv(['NIPA_MR_NUMBER=x']) { nipaReportCheck org: 'acme', project: 'game', state: 'success' }",
                        Result.FAILURE));
        j.assertLogContains("headCommit is not set",
                run("nipaReportCheck org: 'acme', project: 'game', mr: 3, state: 'success'", Result.FAILURE));
        NipaGlobalConfiguration.get().setServers(List.of());
        j.assertLogContains("set server:", run("nipaReportCheck state: 'success'", Result.FAILURE));
    }

    @Test
    void descriptor() {
        NipaReportCheckStep.DescriptorImpl d = j.jenkins.getDescriptorByType(NipaReportCheckStep.DescriptorImpl.class);
        assertEquals("nipaReportCheck", d.getFunctionName());
        assertEquals("Report a Nipa merge request check", d.getDisplayName());
        assertEquals(3, d.doFillStateItems().size());
        assertEquals(1, d.doFillServerItems(null).size());
        NipaReportCheckStep s = new NipaReportCheckStep("success");
        s.setName(" ");
        assertEquals("jenkins", s.getName());
        s.setServer("nipa");
        s.setOrg("acme");
        s.setProject("game");
        s.setMr(3);
        s.setHeadCommit("c1");
        s.setDetailsUrl("u");
        assertEquals("nipa", s.getServer());
        assertEquals("acme", s.getOrg());
        assertEquals("game", s.getProject());
        assertEquals(3, s.getMr());
        assertEquals("c1", s.getHeadCommit());
        assertEquals("u", s.getDetailsUrl());
        assertEquals("success", s.getState());
    }

    @Test
    void serverItemsForJob() throws Exception {
        WorkflowJob p = j.createProject(WorkflowJob.class);
        NipaReportCheckStep.DescriptorImpl d = j.jenkins.getDescriptorByType(NipaReportCheckStep.DescriptorImpl.class);
        assertEquals(2, d.doFillServerItems(p).size());
    }
}
