package io.nipalab.jenkins.nipa;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;

class WebhookUnitTest {
    private static byte[] b(String s) {
        return s.getBytes(StandardCharsets.UTF_8);
    }

    @Test
    void signature() {
        byte[] body = b("{\"event\":\"ping\"}");
        String sig = WebhookSignature.sign(body, "s3cret");
        assertTrue(sig.startsWith("sha256="));
        assertTrue(WebhookSignature.verify(body, "s3cret", sig));
        assertFalse(WebhookSignature.verify(body, "other", sig));
        assertFalse(WebhookSignature.verify(b("{}"), "s3cret", sig));
        assertFalse(WebhookSignature.verify(body, "s3cret", null));
        assertFalse(WebhookSignature.verify(body, "s3cret", sig.substring(7)));
        assertFalse(WebhookSignature.verify(body, "", sig));
        assertFalse(WebhookSignature.verify(body, null, sig));
        // known vector: HMAC-SHA256("key", "The quick brown fox jumps over the lazy dog")
        assertEquals("sha256=f7bc83f430538424b13298e6aa6fb143ef4d59a14946175997479dbc2d1a3cd8",
                WebhookSignature.sign(b("The quick brown fox jumps over the lazy dog"), "key"));
    }

    @Test
    void deliveryCacheIsBoundedLru() {
        DeliveryCache c = new DeliveryCache(2);
        assertTrue(c.add("a"));
        assertFalse(c.add("a"));
        assertTrue(c.add("b"));
        assertTrue(c.add("c"));
        assertEquals(2, c.count());
        assertTrue(c.add("b") == false);
        assertTrue(c.add("a"), "a was evicted");
        c.remove("a");
        assertTrue(c.add("a"));
    }

    @Test
    void deliveryCacheAddAllIsAllOrNothing() {
        DeliveryCache c = new DeliveryCache(3);
        assertTrue(c.addAll(List.of("bodyA", "d1")));
        // replays of body A under fresh ids are rejected and record nothing
        for (int i = 2; i < 10; i++) {
            assertFalse(c.addAll(List.of("bodyA", "d" + i)));
        }
        assertEquals(2, c.count(), "rejected duplicates must not grow (or flush) the LRU");
        // a reused delivery id on a new body is rejected without marking the body seen
        assertFalse(c.addAll(List.of("bodyB", "d1")));
        assertTrue(c.addAll(List.of("bodyB", "d2")), "bodyB's genuine delivery is still accepted");
        assertTrue(c.addAll(List.of("bodyC")));
        assertFalse(c.addAll(List.of("bodyC")));
    }

    @Test
    void parsesPayloads() throws IOException {
        WebhookPayload push = WebhookPayload.parse(b("{\"event\":\"push\",\"actor\":{\"username\":\"alice\"},"
                + "\"organization\":{\"slug\":\"acme\"},\"project\":{\"slug\":\"game\"},"
                + "\"changes\":[{\"branch\":\"main\",\"after\":\"c2\",\"deleted\":false}]}"));
        assertEquals(WebhookPayload.Kind.BRANCH, push.kind());
        assertEquals("main", push.refLabel());
        assertEquals("alice", push.actor());
        assertEquals("acme", push.org());

        WebhookPayload deleted = WebhookPayload.parse(b("{\"event\":\"push\",\"changes\":[{\"branch\":\"x\",\"deleted\":true}]}"));
        assertEquals(WebhookPayload.Kind.NONE, deleted.kind());
        assertEquals("", deleted.refLabel());

        WebhookPayload tag = WebhookPayload.parse(b("{\"event\":\"tag.created\",\"tag\":{\"name\":\"v1\",\"commit_id\":\"c\"}}"));
        assertEquals(WebhookPayload.Kind.TAG, tag.kind());
        assertEquals("tag v1", tag.refLabel());
        assertEquals(WebhookPayload.Kind.NONE, WebhookPayload.parse(b("{\"event\":\"tag.created\"}")).kind());

        WebhookPayload mr = WebhookPayload.parse(b("{\"event\":\"mr.created\",\"merge_request\":{\"number\":3,"
                + "\"source_branch\":\"fix\",\"target_branch\":\"main\"}}"));
        assertEquals(WebhookPayload.Kind.MERGE_REQUEST, mr.kind());
        assertEquals("MR !3", mr.refLabel());
        assertEquals("main", mr.mrTarget());
        assertEquals(WebhookPayload.Kind.NONE, WebhookPayload.parse(b("{\"event\":\"mr.created\"}")).kind());
        assertEquals(WebhookPayload.Kind.NONE, WebhookPayload.parse(b("{\"event\":\"lock.release_requested\"}")).kind());

        assertThrows(IOException.class, () -> WebhookPayload.parse(b("[1]")));
        assertThrows(IOException.class, () -> WebhookPayload.parse(b("not json")));
    }

    @Test
    void peekTargetReadsOnlyTheSlugs() {
        assertEquals(new WebhookPayload.Target("acme", "game"), WebhookPayload.peekTarget(b(
                "{\"event\":\"push\",\"changes\":[{\"branch\":\"main\",\"files\":[{\"path\":\"a\"}]}],"
                        + "\"organization\":{\"id\":1,\"meta\":{\"slug\":\"nested\"},\"slug\":\"acme\"},"
                        + "\"project\":{\"slug\":\"game\",\"default_branch\":\"main\"}}")));
        // it stops once both are known, so trailing garbage is left to the full (post-verification) parse
        assertEquals(new WebhookPayload.Target("acme", "game"), WebhookPayload.peekTarget(b(
                "{\"project\":{\"slug\":\"game\"},\"organization\":{\"slug\":\"acme\"},\"x\":")));
        // the first occurrence wins for the peek
        assertEquals("game", WebhookPayload.peekTarget(b("{\"organization\":{\"slug\":\"acme\"},"
                + "\"project\":{\"slug\":\"game\",\"slug\":\"x\"}}")).project());
        assertNull(WebhookPayload.peekTarget(b("{\"organization\":{\"slug\":\"acme\"}}")));
        assertNull(WebhookPayload.peekTarget(b("{\"organization\":{\"slug\":\"\"},\"project\":{\"slug\":\"g\"}}")));
        assertNull(WebhookPayload.peekTarget(b("{\"organization\":\"acme\",\"project\":{\"slug\":\"g\"}}")));
        assertNull(WebhookPayload.peekTarget(b("{\"organization\":{\"slug\":1},\"project\":{\"slug\":\"g\"}}")));
        assertNull(WebhookPayload.peekTarget(b("[{\"organization\":{\"slug\":\"acme\"}}]")));
        assertNull(WebhookPayload.peekTarget(b("garbage")));
        assertNull(WebhookPayload.peekTarget(b("")));
        assertNull(WebhookPayload.peekTarget(b("{\"organization\":{\"slug\":\"acme\"},\"project\":{\"slug\"")));
    }

    @Test
    void triggerMatching() throws IOException {
        NipaTrigger t = new NipaTrigger(" acme ", "game");
        WebhookPayload push = WebhookPayload.parse(b("{\"event\":\"push\",\"organization\":{\"slug\":\"acme\"},"
                + "\"project\":{\"slug\":\"game\"},\"changes\":[{\"branch\":\"feature/x\"}]}"));
        WebhookPayload mr = WebhookPayload.parse(b("{\"event\":\"mr.updated\",\"organization\":{\"slug\":\"acme\"},"
                + "\"project\":{\"slug\":\"game\"},\"merge_request\":{\"number\":1,\"target_branch\":\"main\"}}"));
        WebhookPayload tag = WebhookPayload.parse(b("{\"event\":\"tag.created\",\"organization\":{\"slug\":\"acme\"},"
                + "\"project\":{\"slug\":\"game\"},\"tag\":{\"name\":\"v1\"}}"));
        assertTrue(t.matches("any", push));
        assertFalse(t.matches("any", mr), "mr.updated is not a default event");
        t.setEvents("mr.updated push tag.created");
        assertTrue(t.matches("any", mr));
        t.setServer("nipa");
        assertFalse(t.matches("other", push));
        assertTrue(t.matches("nipa", push));
        t.setBranchRegex("main");
        assertFalse(t.matches("nipa", push));
        assertTrue(t.matches("nipa", mr));
        assertTrue(t.matches("nipa", tag), "tags ignore the branch regex");
        t.setTagRegex("server-v.*");
        assertFalse(t.matches("nipa", tag), "tag regex filters tag names");
        assertTrue(t.matches("nipa", mr), "branch/MR events ignore the tag regex");
        t.setTagRegex("v\\d+");
        assertTrue(t.matches("nipa", tag));
        t.setTagRegex("v");
        assertFalse(t.matches("nipa", tag), "whole-match, not prefix");
        t.setTagRegex("([");
        assertFalse(t.matches("nipa", tag), "invalid tag regex matches nothing");
        t.setTagRegex(" ");
        assertNull(t.getTagRegex());
        assertTrue(t.matches("nipa", tag));
        t.setBranchRegex("feature/.*");
        assertTrue(t.matches("nipa", push));
        t.setBranchRegex("([");
        assertFalse(t.matches("nipa", push));
        assertFalse(new NipaTrigger("acme", "other").matches("nipa", push));
        t.setEvents(" ");
        assertEquals(NipaTrigger.DEFAULT_EVENTS, t.getEvents());
        assertEquals(List.of("push", "tag.created", "mr.created", "mr.synchronized", "mr.reopened"),
                List.copyOf(t.eventSet()));
        assertTrue(NipaTrigger.DescriptorImpl.checkRegex("a.*").kind == hudson.util.FormValidation.Kind.OK);
        assertTrue(NipaTrigger.DescriptorImpl.checkRegex("").kind == hudson.util.FormValidation.Kind.OK);
        assertTrue(NipaTrigger.DescriptorImpl.checkRegex("([").kind == hudson.util.FormValidation.Kind.ERROR);
    }

    @Test
    void causeAndEnvironmentAction() {
        NipaWebhookCause cause = new NipaWebhookCause("push", "alice", "main", "acme", "game");
        assertEquals("Started by Nipa push on main by alice (acme/game)", cause.getShortDescription());
        assertEquals("Started by Nipa ping (acme/game)",
                new NipaWebhookCause("ping", "", "", "acme", "game").getShortDescription());
        assertEquals(cause, new NipaWebhookCause("push", "alice", "main", "acme", "game"));
        assertEquals(cause.hashCode(), new NipaWebhookCause("push", "alice", "main", "acme", "game").hashCode());
        assertFalse(cause.equals("x"));
        assertEquals("push", cause.getEvent());
        assertEquals("alice", cause.getActor());
        assertEquals("main", cause.getRef());
        assertEquals("acme", cause.getOrg());
        assertEquals("game", cause.getProject());

        NipaEnvironmentAction a = new NipaEnvironmentAction(Map.of("NIPA_HEAD_COMMIT", "c1", "NIPA_DELIVERY", "d1"));
        NipaEnvironmentAction sameHead = new NipaEnvironmentAction(Map.of("NIPA_HEAD_COMMIT", "c1", "NIPA_DELIVERY", "d2"));
        NipaEnvironmentAction newHead = new NipaEnvironmentAction(Map.of("NIPA_HEAD_COMMIT", "c2", "NIPA_DELIVERY", "d3"));
        assertFalse(a.shouldSchedule(List.of(sameHead)));
        assertTrue(a.shouldSchedule(List.of(newHead)));
        assertTrue(a.shouldSchedule(List.of()));
        assertEquals("c1", a.getValues().get("NIPA_HEAD_COMMIT"));
    }
}
