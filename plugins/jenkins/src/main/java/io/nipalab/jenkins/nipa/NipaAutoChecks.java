package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.Extension;
import hudson.model.Result;
import hudson.model.Run;
import hudson.model.TaskListener;
import hudson.model.listeners.RunListener;
import java.io.IOException;
import java.io.PrintStream;
import java.time.Duration;
import java.util.logging.Level;
import java.util.logging.Logger;
import jenkins.model.Jenkins;
import jenkins.scm.api.SCMHead;
import jenkins.scm.api.SCMRevision;
import jenkins.scm.api.SCMRevisionAction;
import jenkins.scm.api.SCMSource;

/**
 * Automatic merge request checks for Multibranch {@code MR-<n>} jobs on a
 * {@link NipaSCMSource} with {@link NipaReportChecksTrait}: {@code pending}
 * when the build starts, then {@code success} (result SUCCESS) or
 * {@code failed} (UNSTABLE, FAILURE, ABORTED, NOT_BUILT) when it completes,
 * at the built commit, with the build page as details link.
 *
 * <p>Reports run synchronously on the build's own start/completion (so the
 * build log shows the outcome) with a short timeout, and never fail the
 * build: every error becomes one line in the build log. When the Jenkinsfile
 * called {@code nipaReportCheck} with the same name, the final report is
 * skipped ({@link NipaReportedChecksAction}).
 */
@Extension
public class NipaAutoChecks extends RunListener<Run<?, ?>> {
    private static final Logger LOGGER = Logger.getLogger(NipaAutoChecks.class.getName());
    static final Duration TIMEOUT = Duration.ofSeconds(10);

    /** Who and what an automatic report goes to. */
    record Target(NipaSCMSource source, NipaMergeRequestSCMHead head, String name) {}

    @Override
    public void onStarted(Run<?, ?> run, TaskListener listener) {
        try {
            Target t = target(run);
            if (t == null) {
                return;
            }
            String commit = commit(run, t, true, listener);
            if (commit != null) {
                report(run, t, "pending", commit, listener);
            }
        } catch (RuntimeException e) {
            LOGGER.log(Level.WARNING, "automatic Nipa check for " + run, e);
        }
    }

    @Override
    public void onCompleted(Run<?, ?> run, @NonNull TaskListener listener) {
        try {
            Target t = target(run);
            if (t == null) {
                return;
            }
            if (NipaReportedChecksAction.reported(run, t.name())) {
                listener.getLogger().printf(
                        "Nipa: not reporting check '%s' automatically: the build reported it with nipaReportCheck%n",
                        t.name());
                return;
            }
            String commit = commit(run, t, false, listener);
            if (commit != null) {
                report(run, t, state(run.getResult()), commit, listener);
            }
        } catch (RuntimeException e) {
            LOGGER.log(Level.WARNING, "automatic Nipa check for " + run, e);
        }
    }

    /** SUCCESS is {@code success}; any other result (or none) is {@code failed}. */
    static String state(@CheckForNull Result result) {
        return Result.SUCCESS.equals(result) ? "success" : "failed";
    }

    /** The source, MR head and check name when {@code run} is an MR build that reports checks. */
    @CheckForNull
    static Target target(Run<?, ?> run) {
        SCMSource source = SCMSource.SourceByItem.findSource(run.getParent());
        if (!(source instanceof NipaSCMSource nipa)) {
            return null;
        }
        SCMHead head = SCMHead.HeadByItem.findHead(run.getParent());
        if (!(head instanceof NipaMergeRequestSCMHead mr)) {
            return null;
        }
        NipaReportChecksTrait trait = nipa.reportChecksTrait();
        return trait == null ? null : new Target(nipa, mr, trait.getCheckName());
    }

    /**
     * The built commit: the build's revision (Branch API attaches it when it
     * schedules the build). A manual build only gets it once the Pipeline
     * loads, so at start the head is resolved over REST instead.
     */
    @CheckForNull
    private static String commit(Run<?, ?> run, Target t, boolean atStart, TaskListener listener) {
        SCMRevision rev = SCMRevisionAction.getRevision(t.source(), run);
        if (rev instanceof NipaSCMRevision n) {
            return n.getCommitId();
        }
        if (atStart) {
            try {
                if (t.source().fetch(t.head(), TaskListener.NULL) instanceof NipaSCMRevision n) {
                    return n.getCommitId();
                }
            } catch (IOException e) {
                skip(listener, t, "pending", "cannot resolve the merge request head: " + e.getMessage());
                return null;
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return null;
            }
        }
        skip(listener, t, atStart ? "pending" : "final", "the build has no Nipa revision");
        return null;
    }

    private static void report(Run<?, ?> run, Target t, String state, String commit, TaskListener listener) {
        NipaSCMSource s = t.source();
        long mr = t.head().getNumber();
        PrintStream log = listener.getLogger();
        try {
            NipaModels.CheckRequest request = new NipaModels.CheckRequest(t.name(), state, detailsUrl(run), commit);
            s.binding().client().reportCheck(s.getOrg(), s.getProject(), mr, request, TIMEOUT);
            log.printf("Nipa: reported check '%s' = %s on %s/%s !%d at %s%n",
                    t.name(), state, s.getOrg(), s.getProject(), mr, commit);
        } catch (NipaApiException e) {
            if (e.isConflict()) {
                skip(listener, t, state, "skipped, MR head moved past " + commit);
            } else {
                skip(listener, t, state, e.getMessage());
            }
        } catch (IOException e) {
            skip(listener, t, state, e.getMessage());
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            skip(listener, t, state, "interrupted");
        }
    }

    private static void skip(TaskListener listener, Target t, String state, String why) {
        listener.getLogger().printf("Nipa: check '%s' = %s on %s/%s !%d not reported: %s%n", t.name(), state,
                t.source().getOrg(), t.source().getProject(), t.head().getNumber(), why);
    }

    /** The build page, or null when the Jenkins URL is not configured. */
    @CheckForNull
    static String detailsUrl(Run<?, ?> run) {
        String root = Jenkins.get().getRootUrl();
        return root == null ? null : root + run.getUrl();
    }
}
