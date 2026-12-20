package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import hudson.model.Run;
import hudson.model.TaskListener;
import java.io.File;
import java.io.IOException;
import java.util.ArrayList;
import java.util.List;
import jenkins.scm.api.SCMRevisionAction;

/**
 * Computes the changelog of a Multibranch build: the commits from the built
 * commit back to the commit of the previous build of the same job
 * ({@code GET .../commits?branch=&start=<built commit>&limit=}), newest first,
 * capped at {@link #MAX_ENTRIES}. Written as JSON for {@link NipaChangeLogParser}.
 */
final class NipaChangeLog {
    static final int MAX_ENTRIES = 100;
    /** How far back to look for a previous build that recorded a Nipa revision. */
    static final int MAX_PREVIOUS_BUILDS = 20;

    private NipaChangeLog() {}

    /** The commit of the latest earlier build of the job that recorded a Nipa revision, or null. */
    @CheckForNull
    static String previousCommit(Run<?, ?> build) {
        Run<?, ?> prev = build.getPreviousBuild();
        for (int i = 0; prev != null && i < MAX_PREVIOUS_BUILDS; i++, prev = prev.getPreviousBuild()) {
            for (SCMRevisionAction a : prev.getActions(SCMRevisionAction.class)) {
                if (a.getRevision() instanceof NipaSCMRevision r) {
                    return r.getCommitId();
                }
            }
        }
        return null;
    }

    /**
     * The commits after {@code previous} up to {@code commit}. Empty when
     * there is no previous build, nothing changed, or {@code previous} is not
     * in the history of {@code commit} (branch reset, MR rebased); a log line
     * says when the list was capped or the previous commit was not found.
     */
    static List<NipaChangeLogSet.Record> compute(NipaApiClient client, String org, String project,
            @CheckForNull String branch, String commit, @CheckForNull String previous, TaskListener listener)
            throws IOException, InterruptedException {
        List<NipaChangeLogSet.Record> out = new ArrayList<>();
        if (previous == null || previous.equals(commit)) {
            return out;
        }
        List<NipaModels.Commit> log = client.getCommitLog(org, project, branch, commit, MAX_ENTRIES + 1);
        for (NipaModels.Commit c : log) {
            if (previous.equals(c.id())) {
                return out;
            }
            if (out.size() == MAX_ENTRIES) {
                listener.getLogger().printf("Nipa: changelog capped at %d commits (the previous build was at %s)%n",
                        MAX_ENTRIES, previous);
                return out;
            }
            out.add(new NipaChangeLogSet.Record(c.id(), c.message(), c.authorName(), c.authorEmail(),
                    c.createdAtMillis()));
        }
        listener.getLogger().printf("Nipa: the previous build's commit %s is not in the history of %s;"
                + " the changelog is empty%n", previous, commit);
        out.clear();
        return out;
    }

    /** Writes {@code records} to {@code file} (a JSON array). */
    static void write(File file, List<NipaChangeLogSet.Record> records) throws IOException {
        NipaApiClient.MAPPER.writeValue(file, records);
    }
}
