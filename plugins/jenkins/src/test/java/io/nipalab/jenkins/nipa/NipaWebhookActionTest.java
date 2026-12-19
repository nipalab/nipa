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
import java.util.List;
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
        // a body that names no org/project selects no secret: 401 even when "signed"
        assertEquals(401, post(j, "", bytes("garbage"), WebhookSignature.sign(bytes("x"), SECRET), null).status());
        assertEquals(401, post(j, "", bytes("garbage"), WebhookSignature.sign(bytes("garbage"), SECRET), null).status());
        byte[] noProject = bytes("{\"event\":\"push\",\"organization\":{\"slug\":\"acme\"}}");
        assertEquals(401, post(j, "", noProject, WebhookSignature.sign(noProject, SECRET), null).status());
        // the slugs are found, the signature verifies, but the rest is not JSON: 400 only after verification
        byte[] truncated = bytes("{\"organization\":{\"slug\":\"acme\"},\"project\":{\"slug\":\"game\"},\"event\":");
        assertEquals(401, post(j, "", truncated, WebhookSignature.sign(truncated, "wrong"), null).status());
        assertEquals(400, post(j, "", truncated, WebhookSignature.sign(truncated, SECRET), null).status());
        // duplicate keys: the secret was picked by the first project slug, the payload says another
        byte[] dupKeys = bytes("{\"organization\":{\"slug\":\"acme\"},\"project\":{\"slug\":\"game\"},"
                + "\"project\":{\"slug\":\"other\"},\"event\":\"push\"}");
        assertEquals(400, post(j, "", dupKeys, WebhookSignature.sign(dupKeys, SECRET), null).status());
    }

    @Test
    void eachProjectIsVerifiedWithItsOwnSecret() throws Exception {
        TestSupport.addSecret("tools-tok", "nipa_st_tools");
        TestSupport.addSecret("tools-hook", "tools-secret");
        NipaServer server = NipaGlobalConfiguration.get().findServer("nipa");
        server.setProjects(List.of(
                server.getProjects().get(0),
                TestSupport.project("acme", "tools", "tools-tok", "tools-hook"),
                TestSupport.project("acme", "nosecret", "tools-tok", null)));
        FreeStyleProject toolsJob = j.createFreeStyleProject("tools-ci");
        toolsJob.addTrigger(new NipaTrigger("acme", "tools"));
        String tp = "/api/v1/orgs/acme/projects/tools";
        nipa.on("GET " + tp + "/commits?branch=main&limit=1", 200, "[{\"id\":\"t9\"}]");
        byte[] tools = bytes(PUSH.replace("\"slug\":\"game\"", "\"slug\":\"tools\""));
        byte[] game = bytes(PUSH);

        // cross-project secrets are rejected with the same answer as a wrong one
        TestSupport.Reply cross = post(j, "", tools, WebhookSignature.sign(tools, SECRET), "x1");
        assertEquals(401, cross.status());
        assertEquals("invalid signature", cross.body());
        assertEquals(401, post(j, "", game, WebhookSignature.sign(game, "tools-secret"), "x2").status());
        // an unknown project, or one without a webhook secret, is indistinguishable
        byte[] unknown = bytes(PUSH.replace("\"slug\":\"game\"", "\"slug\":\"secret-project\""));
        TestSupport.Reply u = post(j, "", unknown, WebhookSignature.sign(unknown, SECRET), "x3");
        assertEquals(401, u.status());
        assertEquals("invalid signature", u.body());
        byte[] noSecret = bytes(PUSH.replace("\"slug\":\"game\"", "\"slug\":\"nosecret\""));
        assertEquals("invalid signature", post(j, "", noSecret, WebhookSignature.sign(noSecret, SECRET), "x4").body());
        assertTrue(nipa.requests.isEmpty());

        // each project with its own secret; the same delivery id is independent per project
        assertEquals("accepted for 1 job(s)", post(j, "", tools, WebhookSignature.sign(tools, "tools-secret"), "d1").body());
        assertEquals(1, awaitDispatch());
        assertEquals("Bearer nipa_st_tools", nipa.requests.get(0).authorization(), "dispatch uses the tools token");
        assertEquals(tp + "/commits?branch=main&limit=1", nipa.requests.get(0).target());
        assertEquals("acme", toolsJob.getLastBuild().getEnvironment(j.createTaskListener()).get("NIPA_ORG"));
        assertEquals("tools", toolsJob.getLastBuild().getEnvironment(j.createTaskListener()).get("NIPA_PROJECT"));
        assertNull(job.getLastBuild(), "the game job is not triggered by tools");

        assertEquals("accepted for 1 job(s)", post(j, "", game, WebhookSignature.sign(game, SECRET), "d1").body());
        assertEquals(1, awaitDispatch());
        assertEquals("Bearer " + TestSupport.TOKEN, nipa.requests.get(1).authorization(), "dispatch uses the game token");
        assertEquals("game", env.getEnvVars().get("NIPA_PROJECT"));

        assertEquals("duplicate", post(j, "", tools, WebhookSignature.sign(tools, "tools-secret"), "d9").body());
    }

    @Test
    void sameProjectOnTwoServersAndServerNarrowing() throws Exception {
        try (FakeNipa mirror = new FakeNipa()) {
            TestSupport.addSecret("mirror-tok", "nipa_st_mirror");
            TestSupport.addSecret("mirror-hook", "mirror-secret");
            NipaServer second = new NipaServer("mirror", mirror.url());
            second.setProjects(List.of(TestSupport.project("acme", "game", "mirror-tok", "mirror-hook")));
            NipaGlobalConfiguration.get().setServers(List.of(NipaGlobalConfiguration.get().findServer("nipa"), second));
            mirror.on("GET " + P + "/commits?branch=main&limit=1", 200, "[{\"id\":\"m9\"}]");
            FreeStyleProject anyServer = j.createFreeStyleProject("any-server");
            anyServer.addTrigger(new NipaTrigger("acme", "game"));
            CaptureEnvironmentBuilder anyEnv = new CaptureEnvironmentBuilder();
            anyServer.getBuildersList().add(anyEnv);

            byte[] body = bytes(PUSH);
            String mirrorSig = WebhookSignature.sign(body, "mirror-secret");
            // ?server= narrows the candidates to one server's projects
            assertEquals(401, post(j, "?server=nipa", body, mirrorSig, "m1").status());
            assertEquals(401, post(j, "?server=mirror", body, WebhookSignature.sign(body, SECRET), "m2").status());
            assertEquals(401, post(j, "?server=missing", body, mirrorSig, "m3").status());
            // the mirror's secret identifies the mirror binding: only the any-server job matches
            TestSupport.Reply r = post(j, "?server=mirror", body, mirrorSig, "m4");
            assertEquals("accepted for 1 job(s)", r.body());
            assertEquals(1, awaitDispatch());
            assertEquals("mirror", anyEnv.getEnvVars().get("NIPA_SERVER"));
            assertEquals("m9", anyEnv.getEnvVars().get("NIPA_HEAD_COMMIT"));
            assertEquals("Bearer nipa_st_mirror", mirror.requests.get(0).authorization());
            assertTrue(nipa.requests.isEmpty(), "the other server is not called");
            assertNull(job.getLastBuild(), "a job pinned to server nipa ignores the mirror");

            // without ?server= the same body is signed with the nipa secret and deduped per binding
            assertEquals("accepted for 2 job(s)", post(j, "", body, WebhookSignature.sign(body, SECRET), "m4").body());
            assertEquals(2, awaitDispatch());
            assertEquals("nipa", env.getEnvVars().get("NIPA_SERVER"));
            assertEquals("duplicate", post(j, "", body, mirrorSig, "m5").body());
        }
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
        // a configured project no job listens to: verified, but nothing to build
        TestSupport.addSecret("idle-hook", "idle-secret");
        NipaServer server = NipaGlobalConfiguration.get().findServer("nipa");
        server.setProjects(List.of(server.getProjects().get(0), TestSupport.project("acme", "idle", "tok", "idle-hook")));
        byte[] idle = bytes(PUSH.replace("\"slug\":\"game\"", "\"slug\":\"idle\""));
        assertEquals("no matching jobs", post(j, "", idle, WebhookSignature.sign(idle, "idle-secret"), "p3").body());
        // a project that is not configured at all cannot even be verified
        String other = PUSH.replace("\"slug\":\"game\"", "\"slug\":\"unknown\"");
        assertEquals("invalid signature", send(other, "p4").body());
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
