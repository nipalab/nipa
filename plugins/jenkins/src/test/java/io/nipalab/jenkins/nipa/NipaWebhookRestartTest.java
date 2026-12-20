package io.nipalab.jenkins.nipa;

import static io.nipalab.jenkins.nipa.TestSupport.bytes;
import static io.nipalab.jenkins.nipa.TestSupport.envelope;
import static io.nipalab.jenkins.nipa.TestSupport.post;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

import hudson.ExtensionList;
import java.io.File;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.logging.Level;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.extension.RegisterExtension;
import org.jvnet.hudson.test.LogRecorder;
import org.jvnet.hudson.test.junit.jupiter.JenkinsSessionExtension;

/** The webhook dedupe cache survives a Jenkins restart. */
class NipaWebhookRestartTest {
    @RegisterExtension
    private final JenkinsSessionExtension sessions = new JenkinsSessionExtension();

    private static final byte[] PING = bytes(envelope("ping", ""));

    private static String sign(byte[] body) {
        return WebhookSignature.sign(body, TestSupport.SECRET);
    }

    @Test
    void aReplayAfterARestartIsADuplicate() throws Throwable {
        byte[] other = bytes(envelope("ping", "\"note\":\"second\""));
        sessions.then(j -> {
            TestSupport.configureServer("http://127.0.0.1:9");
            assertEquals("pong", post(j, "", PING, sign(PING), "d1").body());
            assertEquals("duplicate", post(j, "", PING, sign(PING), "d1").body());
            assertEquals("pong", post(j, "", other, sign(other), "d2").body());
            // shut down before the write-behind delay: the terminator flushes
        });
        sessions.then(j -> {
            Path file = new File(j.jenkins.getRootDir(), NipaWebhookAction.DELIVERY_CACHE_FILE).toPath();
            assertTrue(Files.readString(file).startsWith(DeliveryCache.HEADER + "\n"));
            assertEquals(4, ExtensionList.lookupSingleton(NipaWebhookAction.class).deliveries().count());
            // the same delivery, and the same body under a fresh delivery id
            assertEquals("duplicate", post(j, "", PING, sign(PING), "d1").body());
            assertEquals("duplicate", post(j, "", PING, sign(PING), "d9").body());
            assertEquals("duplicate", post(j, "", other, sign(other), null).body());
            byte[] fresh = bytes(envelope("ping", "\"note\":\"third\""));
            assertEquals("pong", post(j, "", fresh, sign(fresh), "d3").body());
            // the write-behind save lands within its delay
            long deadline = System.currentTimeMillis() + 10_000;
            while (!Files.readString(file).contains("@d3") && System.currentTimeMillis() < deadline) {
                Thread.sleep(50);
            }
            assertTrue(Files.readString(file).contains("nipa/acme/game@d3"), Files.readString(file));
            assertTrue(!Files.readString(file).contains(TestSupport.SECRET), "no secret on disk");
        });
    }

    @Test
    void aCorruptCacheFileStartsEmpty() throws Throwable {
        sessions.then(j -> {
            TestSupport.configureServer("http://127.0.0.1:9");
            assertEquals("pong", post(j, "", PING, sign(PING), "d1").body());
            NipaWebhookAction.flushDeliveries();
            Files.writeString(new File(j.jenkins.getRootDir(), NipaWebhookAction.DELIVERY_CACHE_FILE).toPath(),
                    "\u0000\u0001 not a cache", StandardCharsets.UTF_8);
        });
        try (LogRecorder log = new LogRecorder().record(DeliveryCache.class, Level.WARNING).capture(10)) {
            sessions.then(j -> {
                assertEquals(0, ExtensionList.lookupSingleton(NipaWebhookAction.class).deliveries().count());
                assertEquals("pong", post(j, "", PING, sign(PING), "d1").body(), "the corrupt cache was dropped");
                assertTrue(log.getMessages().stream().anyMatch(m -> m.contains("unknown format")), log.getMessages()
                        .toString());
            });
        }
    }
}
