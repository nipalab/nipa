package io.nipalab.jenkins.nipa;

import hudson.model.CauseAction;
import hudson.model.Job;
import hudson.security.ACL;
import hudson.security.ACLContext;
import hudson.triggers.Trigger;
import java.io.IOException;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.logging.Level;
import java.util.logging.Logger;
import jenkins.model.Jenkins;
import jenkins.model.ParameterizedJobMixIn;

/** Finds the jobs a webhook targets, resolves the revision and schedules them. */
final class NipaWebhookDispatcher {
    private static final Logger LOGGER = Logger.getLogger(NipaWebhookDispatcher.class.getName());

    /** The ref and head commit as confirmed by the REST API. */
    record Resolved(String branch, String tag, long mrNumber, String mrSource, String mrTarget, String headCommit) {}

    private NipaWebhookDispatcher() {}

    /** Jobs whose {@link NipaTrigger} matches; runs as SYSTEM so every job is visible. */
    static List<Job<?, ?>> matchingJobs(String serverId, WebhookPayload payload) {
        List<Job<?, ?>> jobs = new ArrayList<>();
        try (ACLContext ignored = ACL.as2(ACL.SYSTEM2)) {
            for (Job<?, ?> job : Jenkins.get().allItems(Job.class)) {
                if (!(job instanceof ParameterizedJobMixIn.ParameterizedJob<?, ?> pj) || pj.isDisabled()) {
                    continue;
                }
                for (Trigger<?> t : pj.getTriggers().values()) {
                    if (t instanceof NipaTrigger nt && nt.matches(serverId, payload)) {
                        jobs.add(job);
                        break;
                    }
                }
            }
        }
        return jobs;
    }

    /**
     * Resolves the head through the REST API (the payload is not trusted for the
     * revision) and returns null when the ref no longer exists.
     */
    static Resolved resolve(NipaApiClient client, WebhookPayload p) throws IOException, InterruptedException {
        try {
            return switch (p.kind()) {
                case BRANCH -> new Resolved(
                        p.branch(), "", 0, "", "", client.getBranchHead(p.org(), p.project(), p.branch()));
                case TAG -> {
                    NipaModels.Tag tag = client.getTag(p.org(), p.project(), p.tag());
                    yield blank(tag.commitId()) ? null : new Resolved("", tag.name(), 0, "", "", tag.commitId());
                }
                case MERGE_REQUEST -> {
                    NipaModels.MergeRequest mr = client.getMergeRequest(p.org(), p.project(), p.mrNumber());
                    String head = client.getBranchHead(p.org(), p.project(), mr.sourceBranch());
                    yield new Resolved(
                            mr.sourceBranch(), "", mr.number(), mr.sourceBranch(), mr.targetBranch(), head);
                }
                case NONE -> null;
            };
        } catch (NipaApiException e) {
            if (e.isNotFound()) {
                return null;
            }
            throw e;
        }
    }

    /**
     * Resolves with the matched project's token and schedules. Returns the number of scheduled builds; throws on a
     * transient failure (the caller forgets the delivery so a redelivery retries).
     */
    static int resolveAndSchedule(NipaBinding binding, String delivery, WebhookPayload p, List<Job<?, ?>> jobs)
            throws IOException, InterruptedException {
        Resolved r = resolve(binding.client(), p);
        if (r == null) {
            LOGGER.log(Level.INFO, "Nipa webhook {0} ({1} {2}/{3} {4}): ref not found on the server, nothing scheduled",
                    new Object[] {delivery, p.event(), p.org(), p.project(), p.refLabel()});
            return 0;
        }
        NipaWebhookCause cause = new NipaWebhookCause(p.event(), p.actor(), p.refLabel(), p.org(), p.project());
        Map<String, String> env = environment(binding.serverId(), delivery, p, r);
        int scheduled = 0;
        try (ACLContext ignored = ACL.as2(ACL.SYSTEM2)) {
            for (Job<?, ?> job : jobs) {
                if (ParameterizedJobMixIn.scheduleBuild2(
                                job, -1, new CauseAction(cause), new NipaEnvironmentAction(env))
                        != null) {
                    scheduled++;
                    LOGGER.log(Level.FINE, "Nipa webhook {0} scheduled {1}", new Object[] {delivery, job.getFullName()});
                }
            }
        }
        return scheduled;
    }

    static Map<String, String> environment(String serverId, String delivery, WebhookPayload p, Resolved r) {
        Map<String, String> env = new LinkedHashMap<>();
        env.put("NIPA_SERVER", serverId);
        env.put("NIPA_EVENT", p.event());
        env.put(NipaEnvironmentAction.DELIVERY, delivery == null ? "" : delivery);
        env.put("NIPA_ORG", p.org());
        env.put("NIPA_PROJECT", p.project());
        env.put("NIPA_BRANCH", r.branch());
        env.put("NIPA_TAG", r.tag());
        env.put("NIPA_MR_NUMBER", r.mrNumber() > 0 ? Long.toString(r.mrNumber()) : "");
        env.put("NIPA_MR_SOURCE", r.mrSource());
        env.put("NIPA_MR_TARGET", r.mrTarget());
        env.put("NIPA_HEAD_COMMIT", r.headCommit());
        return env;
    }

    private static boolean blank(String s) {
        return s == null || s.isBlank();
    }
}
