package io.nipalab.jenkins.nipa;

import java.util.Collection;
import java.util.LinkedHashMap;
import java.util.Map;

/** Bounded in-memory LRU of seen {@code X-Nipa-Delivery} ids. */
final class DeliveryCache {
    private final Map<String, Boolean> seen;

    DeliveryCache(int capacity) {
        this.seen = new LinkedHashMap<>(16, 0.75f, true) {
            private static final long serialVersionUID = 1L;

            @Override
            protected boolean removeEldestEntry(Map.Entry<String, Boolean> eldest) {
                return size() > capacity;
            }
        };
    }

    /** Records the id; false when it was already seen. */
    synchronized boolean add(String id) {
        return seen.put(id, Boolean.TRUE) == null;
    }

    /**
     * Records every id only when none was seen before; false (and nothing
     * recorded) otherwise. All-or-nothing, so a rejected duplicate can neither
     * flush other entries out of the LRU nor mark its other keys as seen.
     */
    synchronized boolean addAll(Collection<String> ids) {
        for (String id : ids) {
            if (seen.containsKey(id)) {
                return false;
            }
        }
        for (String id : ids) {
            seen.put(id, Boolean.TRUE);
        }
        return true;
    }

    /** Forgets an id so a redelivery is processed again (after a transient failure). */
    synchronized void remove(String id) {
        seen.remove(id);
    }

    synchronized int count() {
        return seen.size();
    }
}
