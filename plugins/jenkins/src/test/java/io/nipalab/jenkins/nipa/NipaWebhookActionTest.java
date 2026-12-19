package io.nipalab.jenkins.nipa;

import static io.nipalab.jenkins.nipa.TestSupport.SECRET;
import static io.nipalab.jenkins.nipa.TestSupport.bytes;
import static io.nipalab.jenkins.nipa.TestSupport.envelope;
import static io.nipalab.jenkins.nipa.TestSupport.post;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import hudson.ExtensionList;
import hudson.model.FreeStyleBuild;
import hudson.model.FreeStyleProject;
import java.util.Arrays;
import java.util.concurrent.TimeUnit;
import org.jenkinsci.plugins.workflow.cps.CpsFlowDefinition;
import org.jenkinsci.plugins.workflow.job.WorkflowJob;
import org.jenkinsci.plugins.workflow.job.WorkflowRun;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.jvnet.hudson.test.CaptureEnvironmentBuilder;
import org.jvnet.hudson.test.JenkinsRule;
import org.jvnet.hudson.test.junit.jupiter.WithJenkins;

@WithJenkins
class NipaWebhookActionTest {
    private static final String P = "/api/v1/orgs/acme/projects/game";
    private static final String PUSH = envelope("push",
            "\"changes\":[{\"branch\":\"main\",\"created\":false,\"deleted\":false,\"before\":\"c1\",\"after\":\"c2\",\"files\":[]}]");

    private JenkinsRule j;
    private FakeNipa nipa;
    private FreeStyleProject job;
    private CaptureEnvironmentBuilder env;

    @BeforeEach
    void setUp(JenkinsRule rule) throws Exception {
        j = rule;
        j.jenkins.setQuietPeriod(0);
        nipa = new FakeNipa();
        TestSupport.configureServer(nipa.url());
        job = j.createFreeStyleProject("game-ci");
        NipaTrigger trigger = new NipaTrigger("acme", "game");
        trigger.setServer("nipa");
        job.addTrigger(trigger);
        env = new CaptureEnvironmentBuilder();
        job.getBuildersList().add(env);
        nipa.on("GET " + P + "/commits?branch=main&limit=1", 200, "[{\"id\":\"c9\",\"message\":\"m\"}]");
    }

    @AfterEach
    void tearDown() {
        nipa.close();
    }

    private NipaWebhookAction action() {
        return ExtensionList.lookupSingleton(NipaWebhookAction.class);
    }

    private TestSupport.Reply send(String payload, String delivery) throws Exception {
        byte[] body = bytes(payload);
        return post(j, "", body, WebhookSignature.sign(body, SECRET), delivery);
    }

    private int awaitDispatch() throws Exception {
        int n = action().lastDispatch.get(30, TimeUnit.SECONDS);
        j.waitUntilNoActivity();
        return n;
    }

    @Test
    void pushSchedulesBuildWithServerResolvedHead() throws Exception {
        TestSupport.Reply r = send(PUSH, "d1");
        assertEquals(202, r.status(), r.body());
        assertEquals(1, awaitDispatch());
        FreeStyleBuild b = job.getLastBuild();
        assertNotNull(b);
        j.assertBuildStatusSuccess(b);
        assertEquals("c9", env.getEnvVars().get("NIPA_HEAD_COMMIT"), "head comes from the REST API, not the payload");
        assertEquals("push", env.getEnvVars().get("NIPA_EVENT"));
        assertEquals("d1", env.getEnvVars().get("NIPA_DELIVERY"));
        assertEquals("acme", env.getEnvVars().get("NIPA_ORG"));
        assertEquals("game", env.getEnvVars().get("NIPA_PROJECT"));
        assertEquals("main", env.getEnvVars().get("NIPA_BRANCH"));
        assertEquals("nipa", env.getEnvVars().get("NIPA_SERVER"));
        assertEquals("", env.getEnvVars().get("NIPA_TAG"));
        NipaWebhookCause cause = b.getCause(NipaWebhookCause.class);
        assertEquals("Started by Nipa push on main by alice (acme/game)", cause.getShortDescription());
        assertEquals("Bearer " + TestSupport.TOKEN, nipa.requests.get(0).authorization());

        TestSupport.Reply dup = send(PUSH, "d1");
        assertEquals(200, dup.status());
        assertEquals("duplicate", dup.body());
    }

    @Test
    void replayedBodyWithFreshDeliveryIdIsDuplicate() throws Exception {
        assertEquals(202, send(PUSH, "r1").status());
        assertEquals(1, awaitDispatch());
        // the delivery header is unsigned: a captured body resent under a new id must not rebuild
        TestSupport.Reply replay = send(PUSH, "r2");
        assertEquals(200, replay.status());
        assertEquals("duplicate", replay.body());
        TestSupport.Reply noId = send(PUSH, null);
        assertEquals("duplicate", noId.body());
        j.waitUntilNoActivity();
        assertEquals(1, job.getBuilds().size());
        // a different signed body (another event) is still accepted
        assertEquals(202, send(PUSH.replace("\"c2\"", "\"c3\""), "r3").status());
        assertEquals(1, awaitDispatch());
    }

    @Test
    void rejectedDuplicateDoesNotMarkItsBodySeen() throws Exception {
        assertEquals(202, send(PUSH, "k1").status());
        assertEquals(1, awaitDispatch());
        String other = PUSH.replace("\"c2\"", "\"c4\"");
        // reused delivery id with a new body: rejected, but the body must stay unseen
        assertEquals("duplicate", send(other, "k1").body());
        assertEquals(202, send(other, "k2").status(), "the body's genuine delivery is accepted");
        assertEquals(1, awaitDispatch());
    }

    @Test
    void mergeRequestResolvesSourceHead() throws Exception {
        nipa.on("GET " + P + "/merge-requests/3", 200,
                "{\"id\":\"m\",\"number\":3,\"status\":\"open\",\"source_branch\":\"fix\",\"target_branch\":\"main\"}");
        nipa.on("GET " + P + "/commits?branch=fix&limit=1", 200, "[{\"id\":\"c5\"}]");
        TestSupport.Reply r = send(envelope("mr.created",
                "\"merge_request\":{\"number\":3,\"source_branch\":\"spoofed\",\"target_branch\":\"main\",\"state\":\"open\"}"), "d2");
        assertEquals(202, r.status());
        assertEquals(1, awaitDispatch());
        assertEquals("3", env.getEnvVars().get("NIPA_MR_NUMBER"));
        assertEquals("fix", env.getEnvVars().get("NIPA_MR_SOURCE"));
        assertEquals("main", env.getEnvVars().get("NIPA_MR_TARGET"));
        assertEquals("c5", env.getEnvVars().get("NIPA_HEAD_COMMIT"));
    }

    @Test
    void tagCreatedResolvesTagCommit() throws Exception {
        nipa.on("GET " + P + "/tags/v1", 200, "{\"id\":\"t\",\"name\":\"v1\",\"commit_id\":\"c4\"}");
        assertEquals(202, send(envelope("tag.created", "\"tag\":{\"name\":\"v1\",\"commit_id\":\"zz\"}"), "d3").status());
        assertEquals(1, awaitDispatch());
        assertEquals("v1", env.getEnvVars().get("NIPA_TAG"));
        assertEquals("c4", env.getEnvVars().get("NIPA_HEAD_COMMIT"));
    }

    @Test
    void refMissingOnServerIsNotScheduled() throws Exception {
        String payload = envelope("push", "\"changes\":[{\"branch\":\"gone\",\"after\":\"c2\"}]");
        assertEquals(202, send(payload, "d4").status());
        assertEquals(0, awaitDispatch());
        assertNull(job.getLastBuild());
        // a tag without a commit is treated the same way
        nipa.on("GET " + P + "/tags/v0", 200, "{\"id\":\"t\",\"name\":\"v0\",\"commit_id\":\"\"}");
        assertEquals(202, send(envelope("tag.created", "\"tag\":{\"name\":\"v0\"}"), "d4b").status());
        assertEquals(0, awaitDispatch());
        assertNull(job.getLastBuild());
    }

    @Test
    void transientFailureForgetsDeliveryForRedelivery() throws Exception {
        nipa.on("GET " + P + "/commits?branch=main&limit=1", 500, "{\"error\":\"boom\"}");
        assertEquals(202, send(PUSH, "d5").status());
        assertEquals(0, awaitDispatch());
        nipa.on("GET " + P + "/commits?branch=main&limit=1", 200, "[{\"id\":\"c9\"}]");
        assertEquals(202, send(PUSH, "d5").status(), "the redelivery is processed again");
        assertEquals(1, awaitDispatch());
    }

    @Test
    void signatureChecks() throws Exception {
        byte[] body = bytes(PUSH);
        assertEquals(401, post(j, "", body, null, "x").status());
        assertEquals(401, post(j, "", body, WebhookSignature.sign(body, "wrong"), "x").status());
        assertEquals(401, post(j, "", body, "sha1=abc", "x").status());
        assertEquals(401, post(j, "?server=other", body, WebhookSignature.sign(body, SECRET), "x").status());
        TestSupport.Reply ok = post(j, "?server=nipa", body, WebhookSignature.sign(body, SECRET), "x");
        assertEquals(202, ok.status());
        awaitDispatch();
        // bad signature is rejected before parsing: garbage with a wrong signature is 401, not 400
        assertEquals(401, post(j, "", bytes("garbage"), WebhookSignature.sign(bytes("x"), SECRET), null).status());
        assertEquals(400, post(j, "", bytes("garbage"), WebhookSignature.sign(bytes("garbage"), SECRET), null).status());
    }

    @Test
    void oversizedBodyAndWrongMethod() throws Exception {
        byte[] big = new byte[NipaWebhookAction.MAX_BODY_BYTES + 1];
        Arrays.fill(big, (byte) ' ');
        assertEquals(413, TestSupport.postChunked(j, big, WebhookSignature.sign(big, SECRET)).status());
        assertEquals(405, TestSupport.get(j).status());
    }

    @Test
    void pingAndNonMatchingEvents() throws Exception {
        TestSupport.Reply ping = send(envelope("ping", ""), "p1");
        assertEquals(200, ping.status());
        assertEquals("pong", ping.body());
        TestSupport.Reply filtered = send(envelope("mr.updated", "\"merge_request\":{\"number\":3}"), "p2");
        assertEquals("no matching jobs", filtered.body());
        String other = PUSH.replace("\"slug\":\"game\"", "\"slug\":\"unknown\"");
        assertEquals("no matching jobs", send(other, "p3").body());
        j.waitUntilNoActivity();
        assertNull(job.getLastBuild());
        assertTrue(nipa.requests.isEmpty(), "nothing is resolved when no job matches");
    }

    @Test
    void disabledJobIsSkipped() throws Exception {
        job.disable();
        assertEquals("no matching jobs", send(PUSH, "x1").body());
    }

    @Test
    void pipelineJobWithBranchRegexGetsEnv() throws Exception {
        WorkflowJob p = j.createProject(WorkflowJob.class, "pipe");
        p.setDefinition(new CpsFlowDefinition("echo \"head=${env.NIPA_HEAD_COMMIT} branch=${env.NIPA_BRANCH}\"", true));
        NipaTrigger t = new NipaTrigger("acme", "game");
        t.setBranchRegex("release/.*");
        p.addTrigger(t);
        nipa.on("GET " + P + "/commits?branch=release%2F1&limit=1", 200, "[{\"id\":\"c8\"}]");

        // main does not match the pipeline's regex: only the freestyle job builds
        assertEquals("accepted for 1 job(s)", send(PUSH, "r1").body());
        assertEquals(1, awaitDispatch());
        assertNull(p.getLastBuild());

        String release = envelope("push", "\"changes\":[{\"branch\":\"release/1\",\"after\":\"c8\"}]");
        assertEquals("accepted for 2 job(s)", send(release, "r2").body());
        assertEquals(2, awaitDispatch());
        WorkflowRun run = p.getLastBuild();
        j.assertBuildStatusSuccess(run);
        j.assertLogContains("head=c8 branch=release/1", run);
    }

    @Test
    void pipelineTriggersSymbol() throws Exception {
        WorkflowJob p = j.createProject(WorkflowJob.class, "declared");
        p.setDefinition(new CpsFlowDefinition(
                "properties([pipelineTriggers([nipa(server: 'nipa', org: 'acme', project: 'game', events: 'push', branchRegex: 'main')])])",
                true));
        j.buildAndAssertSuccess(p);
        NipaTrigger t = (NipaTrigger) p.getTriggers().values().stream()
                .filter(NipaTrigger.class::isInstance).findFirst().orElseThrow();
        assertEquals("push", t.getEvents());
        assertEquals("main", t.getBranchRegex());
        assertEquals("nipa", t.getServer());
    }
}
