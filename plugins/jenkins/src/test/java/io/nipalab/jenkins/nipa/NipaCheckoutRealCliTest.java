package io.nipalab.jenkins.nipa;

import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import hudson.FilePath;
import hudson.model.Result;
import hudson.tools.ToolProperty;
import java.io.File;
import java.util.List;
import org.jenkinsci.plugins.workflow.cps.CpsFlowDefinition;
import org.jenkinsci.plugins.workflow.job.WorkflowJob;
import org.jenkinsci.plugins.workflow.job.WorkflowRun;
import org.junit.jupiter.api.Test;
import org.jvnet.hudson.test.JenkinsRule;
import org.jvnet.hudson.test.junit.jupiter.WithJenkins;

/**
 * Optional end-to-end check against a real server with the real {@code nipa}
 * binary. Skipped unless all of these are set: {@code NIPA_IT_CLI} (path to
 * {@code bin/nipa}), {@code NIPA_IT_SERVER} (server URL), {@code NIPA_IT_ORG},
 * {@code NIPA_IT_PROJECT} and {@code NIPA_IT_TOKEN} (a {@code contents:read}
 * service token of that project). CI never sets them.
 */
@WithJenkins
class NipaCheckoutRealCliTest {
    @Test
    void clonesAndUpdatesWithTheRealCli(JenkinsRule j) throws Exception {
        String cli = System.getenv("NIPA_IT_CLI");
        String url = System.getenv("NIPA_IT_SERVER");
        String org = System.getenv("NIPA_IT_ORG");
        String project = System.getenv("NIPA_IT_PROJECT");
        String token = System.getenv("NIPA_IT_TOKEN");
        assumeTrue(cli != null && url != null && org != null && project != null && token != null,
                "set NIPA_IT_CLI, NIPA_IT_SERVER, NIPA_IT_ORG, NIPA_IT_PROJECT and NIPA_IT_TOKEN to run");

        TestSupport.addSecret("it-token", token);
        NipaServer server = new NipaServer("it", url);
        server.setProjects(List.of(TestSupport.project(org, project, "it-token", null)));
        NipaGlobalConfiguration.get().setServers(List.of(server));
        j.jenkins.getDescriptorByType(NipaInstallation.DescriptorImpl.class).setInstallations(
                new NipaInstallation("real", new File(cli).getAbsoluteFile().getParent(), List.<ToolProperty<?>>of()));

        WorkflowJob p = j.createProject(WorkflowJob.class);
        p.setDefinition(new CpsFlowDefinition(
                "node { nipaCheckout org: '" + org + "', project: '" + project + "', dir: 'co' }", true));
        WorkflowRun first = j.assertBuildStatus(Result.SUCCESS, p.scheduleBuild2(0));
        j.assertLogContains("Nipa: cloning", first);
        j.assertLogNotContains(token, first);
        FilePath co = j.jenkins.getWorkspaceFor(p).child("co");
        assertTrue(co.child(".nipa").child("config").exists());

        WorkflowRun second = j.assertBuildStatus(Result.SUCCESS, p.scheduleBuild2(0));
        j.assertLogContains("Nipa: updating the working copy", second);
    }
}
