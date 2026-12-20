package io.nipalab.jenkins.nipa;

import hudson.model.InvisibleAction;
import hudson.model.Run;
import java.util.Set;
import java.util.TreeSet;

/**
 * The check names a build reported itself with {@code nipaReportCheck}. A
 * name listed here suppresses the automatic final report of
 * {@link NipaAutoChecks} for that build: the manual call wins.
 */
public class NipaReportedChecksAction extends InvisibleAction {
    private final TreeSet<String> names = new TreeSet<>();

    /** Records that {@code run} reported check {@code name} itself. */
    static void record(Run<?, ?> run, String name) {
        NipaReportedChecksAction action;
        synchronized (NipaReportedChecksAction.class) {
            action = run.getAction(NipaReportedChecksAction.class);
            if (action == null) {
                action = new NipaReportedChecksAction();
                run.addAction(action);
            }
        }
        action.add(name);
    }

    /** Whether {@code run} reported check {@code name} with {@code nipaReportCheck}. */
    static boolean reported(Run<?, ?> run, String name) {
        NipaReportedChecksAction action = run.getAction(NipaReportedChecksAction.class);
        return action != null && action.contains(name);
    }

    synchronized void add(String name) {
        names.add(name);
    }

    synchronized boolean contains(String name) {
        return names.contains(name);
    }

    public synchronized Set<String> getNames() {
        return Set.copyOf(names);
    }
}
