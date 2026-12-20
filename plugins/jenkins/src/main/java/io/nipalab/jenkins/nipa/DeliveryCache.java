package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import hudson.util.AtomicFileWriter;
import java.io.IOException;
import java.nio.ByteBuffer;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;
import java.util.logging.Level;
import java.util.logging.Logger;

/**
 * Bounded LRU of seen webhook keys ({@code X-Nipa-Delivery} ids and body
 * digests, each prefixed with the project binding id).
 *
 * <p>With a file, the cache survives a Jenkins restart: it is read once when
 * created and written behind: a change schedules one save after
 * {@code saveDelayMillis}, so a burst of deliveries costs one write and the
 * webhook request never waits for the disk. A crash (not an orderly shutdown,
 * which flushes) loses at most the keys recorded during that delay. Writes are
 * atomic ({@link AtomicFileWriter}); a missing file starts empty, an unreadable
 * or foreign one starts empty with a warning.
 */
final class DeliveryCache {
    static final String HEADER = "# nipa-webhook-deliveries v1";
    /** Longer keys (only possible with an unusual delivery id) stay in memory only. */
    static final int MAX_PERSISTED_KEY = 512;
    private static final Logger LOGGER = Logger.getLogger(DeliveryCache.class.getName());

    private final Map<String, Boolean> seen;
    @CheckForNull
    private final Path file;
    @CheckForNull
    private final ScheduledExecutorService scheduler;
    private final long saveDelayMillis;
    private final AtomicBoolean saveScheduled = new AtomicBoolean();
    private final Object writeLock = new Object();

    DeliveryCache(int capacity) {
        this(capacity, null, null, 0);
    }

    /**
     * A cache backed by {@code file} (loaded now), saved through {@code scheduler}
     * {@code saveDelayMillis} after a change.
     */
    DeliveryCache(int capacity, @CheckForNull Path file, @CheckForNull ScheduledExecutorService scheduler,
            long saveDelayMillis) {
        this.seen = new LinkedHashMap<>(16, 0.75f, true) {
            private static final long serialVersionUID = 1L;

            @Override
            protected boolean removeEldestEntry(Map.Entry<String, Boolean> eldest) {
                return size() > capacity;
            }
        };
        this.file = file;
        this.scheduler = scheduler;
        this.saveDelayMillis = saveDelayMillis;
        if (file != null) {
            load(file);
        }
    }

    /** Records the id; false when it was already seen. */
    boolean add(String id) {
        boolean added;
        synchronized (this) {
            added = seen.put(id, Boolean.TRUE) == null;
        }
        changed();
        return added;
    }

    /**
     * Records every id only when none was seen before; false (and nothing
     * recorded) otherwise. All-or-nothing, so a rejected duplicate can neither
     * flush other entries out of the LRU nor mark its other keys as seen.
     */
    boolean addAll(Collection<String> ids) {
        synchronized (this) {
            for (String id : ids) {
                if (seen.containsKey(id)) {
                    return false;
                }
            }
            for (String id : ids) {
                seen.put(id, Boolean.TRUE);
            }
        }
        changed();
        return true;
    }

    /** Forgets an id so a redelivery is processed again (after a transient failure). */
    void remove(String id) {
        boolean removed;
        synchronized (this) {
            removed = seen.remove(id) != null;
        }
        if (removed) {
            changed();
        }
    }

    synchronized int count() {
        return seen.size();
    }

    /** Oldest first. */
    synchronized List<String> keys() {
        return new ArrayList<>(seen.keySet());
    }

    /** Schedules one write-behind save unless one is already pending. */
    private void changed() {
        if (file == null || scheduler == null || !saveScheduled.compareAndSet(false, true)) {
            return;
        }
        try {
            scheduler.schedule(this::flush, saveDelayMillis, TimeUnit.MILLISECONDS);
        } catch (RuntimeException e) {
            // rejected (executor shutting down): write now rather than lose the change
            save();
        }
    }

    /** Writes a pending change now (orderly shutdown); no-op when nothing is pending. */
    void flush() {
        if (saveScheduled.get()) {
            save();
        }
    }

    /** Writes the current keys; a failure is logged and retried with the next change. */
    void save() {
        if (file == null) {
            return;
        }
        synchronized (writeLock) {
            // cleared before the snapshot, so a change after it schedules another save
            saveScheduled.set(false);
            List<String> snapshot = keys();
            try {
                Path parent = file.toAbsolutePath().getParent();
                if (parent != null) {
                    Files.createDirectories(parent);
                }
                try (AtomicFileWriter w = new AtomicFileWriter(file, StandardCharsets.UTF_8)) {
                    try {
                        w.write(HEADER);
                        w.write('\n');
                        for (String k : snapshot) {
                            if (persistable(k)) {
                                w.write(k);
                                w.write('\n');
                            }
                        }
                        w.commit();
                    } finally {
                        w.abort(); // no-op after commit; removes the temporary file otherwise
                    }
                }
            } catch (IOException | RuntimeException e) {
                LOGGER.log(Level.WARNING, "Cannot save the Nipa webhook delivery cache to " + file, e);
            }
        }
    }

    static boolean persistable(String key) {
        return !key.isEmpty() && key.length() <= MAX_PERSISTED_KEY && key.indexOf('\n') < 0 && key.indexOf('\r') < 0;
    }

    private void load(Path from) {
        String text;
        try {
            byte[] data = Files.readAllBytes(from);
            text = StandardCharsets.UTF_8.newDecoder()
                    .onMalformedInput(CodingErrorAction.REPORT)
                    .onUnmappableCharacter(CodingErrorAction.REPORT)
                    .decode(ByteBuffer.wrap(data))
                    .toString();
        } catch (NoSuchFileException e) {
            return;
        } catch (CharacterCodingException e) {
            LOGGER.warning("The Nipa webhook delivery cache " + from + " is not UTF-8 text; starting with an empty"
                    + " cache (it is rewritten with the next delivery)");
            return;
        } catch (IOException e) {
            LOGGER.log(Level.WARNING, "Cannot read the Nipa webhook delivery cache " + from
                    + "; starting with an empty cache", e);
            return;
        }
        String[] lines = text.split("\n", -1);
        if (!HEADER.equals(lines[0].strip())) {
            LOGGER.warning("The Nipa webhook delivery cache " + from + " has an unknown format; starting with an empty"
                    + " cache (it is rewritten with the next delivery)");
            return;
        }
        synchronized (this) {
            for (int i = 1; i < lines.length; i++) {
                String k = lines[i].endsWith("\r") ? lines[i].substring(0, lines[i].length() - 1) : lines[i];
                if (persistable(k)) {
                    seen.put(k, Boolean.TRUE);
                }
            }
        }
    }
}
