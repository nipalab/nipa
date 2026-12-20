package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.scm.SCM;
import hudson.security.ACL;
import hudson.security.ACLContext;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Map;
import jenkins.model.Jenkins;
import jenkins.scm.api.SCMHead;
import jenkins.scm.api.SCMHeadEvent;
import jenkins.scm.api.SCMNavigator;
import jenkins.scm.api.SCMRevision;
import jenkins.scm.api.SCMSource;
import jenkins.scm.api.SCMSourceOwner;

/**
 * A verified Nipa webhook as a Branch API event for the {@link NipaSCMSource}s
 * of the same server/org/project. The heads carry no revision: Branch API
 * re-reads them from the REST API through the source, so the payload's commit
 * ids are never trusted.
 */
final class NipaSCMHeadEvent extends SCMHeadEvent<WebhookPayload> {
    private final String serverId;

    NipaSCMHeadEvent(@NonNull Type type, @NonNull WebhookPayload payload, @NonNull String serverId,
            @CheckForNull String origin) {
        super(type, payload, origin);
        this.serverId = serverId;
    }

    /**
     * {@code push} created/updated/deleted, {@code branch.created}/{@code .deleted},
     * {@code tag.created}/{@code .deleted}, {@code mr.created}/{@code .reopened}
     * (CREATED), {@code mr.synchronized}/{@code .ready_for_review} (UPDATED),
     * {@code mr.closed}/{@code .merged} (REMOVED); null for any other event.
     */
    @CheckForNull
    static Type typeOf(WebhookPayload p) {
        String e = p.event();
        if (e.equals("push") || e.startsWith("branch.")) {
            if (p.branch().isEmpty()) {
                return null;
            }
            if (e.equals("branch.deleted") || (e.equals("push") && p.branchDeleted())) {
                return Type.REMOVED;
            }
            if (e.equals("branch.created") || p.branchCreated()) {
                return Type.CREATED;
            }
            return e.equals("push") ? Type.UPDATED : null;
        }
        if (e.startsWith("tag.")) {
            if (p.tag().isEmpty()) {
                return null;
            }
            return switch (e) {
                case "tag.created" -> Type.CREATED;
                case "tag.deleted" -> Type.REMOVED;
                default -> null;
            };
        }
        if (e.startsWith("mr.") && p.mrNumber() > 0 && !p.mrSource().isEmpty() && !p.mrTarget().isEmpty()) {
            return switch (e) {
                case "mr.created", "mr.reopened" -> Type.CREATED;
                case "mr.synchronized", "mr.ready_for_review" -> Type.UPDATED;
                case "mr.closed", "mr.merged" -> Type.REMOVED;
                default -> null;
            };
        }
        return null;
    }

    /**
     * Fires the event when it maps to one and at least one Multibranch source
     * is bound to this server/org/project. Returns whether it fired.
     */
    static boolean fireIfWanted(String serverId, WebhookPayload p, @CheckForNull String origin) {
        Type type = typeOf(p);
        if (type == null || !anySource(serverId, p)) {
            return false;
        }
        fireNow(new NipaSCMHeadEvent(type, p, serverId, origin));
        return true;
    }

    static boolean anySource(String serverId, WebhookPayload p) {
        try (ACLContext ignored = ACL.as2(ACL.SYSTEM2)) {
            for (SCMSourceOwner owner : Jenkins.get().allItems(SCMSourceOwner.class)) {
                for (SCMSource s : owner.getSCMSources()) {
                    if (s instanceof NipaSCMSource n && n.matches(serverId, p.org(), p.project())) {
                        return true;
                    }
                }
            }
        }
        return false;
    }

    String getServerId() {
        return serverId;
    }

    @Override
    public boolean isMatch(@NonNull SCMNavigator navigator) {
        return false;
    }

    @NonNull
    @Override
    public String getSourceName() {
        return getPayload().project();
    }

    @Override
    public boolean isMatch(@NonNull SCMSource source) {
        WebhookPayload p = getPayload();
        return source instanceof NipaSCMSource n && n.matches(serverId, p.org(), p.project());
    }

    /**
     * The affected heads, without revisions. A merge request event also names
     * its source branch, so the branch job is re-evaluated (excluded while the
     * MR is open, back once it is closed or merged).
     */
    @NonNull
    @Override
    public Map<SCMHead, SCMRevision> heads(@NonNull SCMSource source) {
        if (!isMatch(source)) {
            return Collections.emptyMap();
        }
        WebhookPayload p = getPayload();
        Map<SCMHead, SCMRevision> heads = new LinkedHashMap<>();
        String e = p.event();
        if (e.startsWith("tag.")) {
            heads.put(new NipaTagSCMHead(p.tag(), 0L), null);
        } else if (e.startsWith("mr.")) {
            heads.put(new NipaMergeRequestSCMHead(p.mrNumber(), p.mrSource(), p.mrTarget(), null), null);
            heads.put(new NipaBranchSCMHead(p.mrSource()), null);
        } else {
            heads.put(new NipaBranchSCMHead(p.branch()), null);
        }
        return heads;
    }

    @Override
    public boolean isMatch(@NonNull SCM scm) {
        return false;
    }

    @Override
    public String description() {
        WebhookPayload p = getPayload();
        String ref = p.event().startsWith("tag.") ? "tag " + p.tag()
                : p.event().startsWith("mr.") ? "MR-" + p.mrNumber() : p.branch();
        return "Nipa " + p.event() + " on " + ref + " (" + p.org() + "/" + p.project() + ")";
    }
}
