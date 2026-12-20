package io.nipalab.jenkins.nipa;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import java.util.concurrent.ScheduledThreadPoolExecutor;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The file-backed (restart-proof) dedupe cache of the webhook endpoint. */
class DeliveryCacheTest {
    @TempDir
    Path tmp;

    private final ScheduledThreadPoolExecutor exec = new ScheduledThreadPoolExecutor(1);

    @AfterEach
    void stop() {
        exec.shutdownNow();
    }

    private Path file() {
        return tmp.resolve("nipa-webhook-deliveries.txt");
    }

    private DeliveryCache cache(int capacity, long delayMillis) {
        return new DeliveryCache(capacity, file(), exec, delayMillis);
    }

    @Test
    void savesBehindAndReloads() throws Exception {
        DeliveryCache c = cache(10, 10);
        assertTrue(c.addAll(List.of("nipa/acme/game#aaa", "nipa/acme/game@d1")));
        assertTrue(c.add("nipa/acme/game#bbb"));
        // the delayed save runs once the executor drains
        exec.shutdown();
        assertTrue(exec.awaitTermination(10, TimeUnit.SECONDS));
        assertEquals(DeliveryCache.HEADER + "\nnipa/acme/game#aaa\nnipa/acme/game@d1\nnipa/acme/game#bbb\n",
                Files.readString(file()));

        DeliveryCache reloaded = new DeliveryCache(10, file(), null, 0);
        assertEquals(List.of("nipa/acme/game#aaa", "nipa/acme/game@d1", "nipa/acme/game#bbb"), reloaded.keys());
        assertFalse(reloaded.addAll(List.of("nipa/acme/game#aaa", "nipa/acme/game@d9")), "a replay is a duplicate");
        assertFalse(reloaded.add("nipa/acme/game@d1"));
        assertEquals(3, reloaded.count(), "the rejected replay recorded nothing");
    }

    @Test
    void aBurstOfChangesIsOneWriteAndFlushWritesItNow() throws Exception {
        DeliveryCache c = cache(100, TimeUnit.HOURS.toMillis(1));
        for (int i = 0; i < 50; i++) {
            assertTrue(c.add("k" + i));
        }
        assertEquals(1, exec.getQueue().size(), "one pending save for the whole burst");
        assertFalse(Files.exists(file()), "nothing is written while the delay runs");
        c.flush();
        List<String> lines = Files.readAllLines(file());
        assertEquals(51, lines.size());
        assertEquals("k49", lines.get(50));
        // nothing pending: flush is a no-op, and the file stays as written
        Files.writeString(file(), DeliveryCache.HEADER + "\nother\n");
        c.flush();
        assertEquals(DeliveryCache.HEADER + "\nother\n", Files.readString(file()));
        // a change after the save schedules a new one
        c.remove("k0");
        c.remove("missing");
        assertEquals(2, exec.getQueue().size(), "the first (now stale) task and the new one");
        c.flush();
        assertFalse(Files.readString(file()).contains("k0\n"));
    }

    @Test
    void aRejectedScheduleSavesRightAway() throws Exception {
        exec.shutdown();
        DeliveryCache c = cache(10, 1000);
        assertTrue(c.add("late"));
        assertEquals(DeliveryCache.HEADER + "\nlate\n", Files.readString(file()));
    }

    @Test
    void theBoundHoldsOnDiskAndOnLoad() throws Exception {
        StringBuilder many = new StringBuilder(DeliveryCache.HEADER + "\r\n");
        for (int i = 0; i < 10; i++) {
            many.append("k").append(i).append("\r\n");
        }
        Files.writeString(file(), many.toString());
        DeliveryCache c = cache(3, 0);
        assertEquals(List.of("k7", "k8", "k9"), c.keys(), "only the newest entries are kept");
        assertTrue(c.add("k0"), "k0 was evicted");
        c.flush();
        assertEquals(List.of(DeliveryCache.HEADER, "k8", "k9", "k0"), Files.readAllLines(file()));
    }

    @Test
    void keysThatCannotBeALineStayInMemoryOnly() throws Exception {
        DeliveryCache c = cache(10, 0);
        String longKey = "x".repeat(DeliveryCache.MAX_PERSISTED_KEY + 1);
        assertTrue(c.addAll(List.of("ok", "bad\nkey", "bad\rkey", longKey, "")));
        c.flush();
        exec.shutdown();
        assertTrue(exec.awaitTermination(10, TimeUnit.SECONDS));
        assertEquals(DeliveryCache.HEADER + "\nok\n", Files.readString(file()));
        assertEquals(5, c.count());
        assertTrue(DeliveryCache.persistable("x".repeat(DeliveryCache.MAX_PERSISTED_KEY)));
    }

    @Test
    void aCorruptOrForeignFileStartsEmpty() throws Exception {
        Files.writeString(file(), "<?xml version='1.1'?><garbage/>\nk1\n");
        assertEquals(0, cache(10, 0).count());
        Files.write(file(), new byte[] {'#', ' ', (byte) 0xC3, (byte) 0x28, '\n'});
        assertEquals(0, cache(10, 0).count());
        Files.writeString(file(), "");
        assertEquals(0, cache(10, 0).count());
        // a missing file is the normal first start
        Files.delete(file());
        DeliveryCache fresh = cache(10, 0);
        assertEquals(0, fresh.count());
        // a corrupt file is replaced by the next save
        Files.writeString(file(), "garbage", StandardCharsets.UTF_8);
        DeliveryCache c = cache(10, 0);
        c.add("k");
        c.flush();
        assertEquals(DeliveryCache.HEADER + "\nk\n", Files.readString(file()));
    }

    @Test
    void anUnreadableOrUnwritableFileIsLoggedNotThrown() throws Exception {
        Path dir = file();
        Files.createDirectories(dir.resolve("sub"));
        DeliveryCache c = new DeliveryCache(10, dir, exec, 0);
        assertEquals(0, c.count(), "a directory cannot be read: empty");
        assertTrue(c.add("k"), "the webhook path never fails on the disk");
        c.save();
        exec.shutdown();
        assertTrue(exec.awaitTermination(10, TimeUnit.SECONDS));
        assertTrue(Files.isDirectory(dir));
        try (var left = Files.list(tmp)) {
            assertEquals(List.of(dir), left.toList(), "a failed save leaves no temporary file");
        }
        // in memory only: no file, no scheduler
        DeliveryCache memory = new DeliveryCache(2);
        assertTrue(memory.add("a"));
        memory.flush();
        memory.save();
        assertEquals(1, memory.count());
    }
}
