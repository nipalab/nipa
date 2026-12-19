package io.nipalab.jenkins.nipa;

import hudson.model.Cause;
import java.util.Objects;

/** "Started by Nipa push to main by alice (acme/game)". */
public class NipaWebhookCause extends Cause {
    private final String event;
    private final String actor;
    private final String ref;
    private final String org;
    private final String project;

    public NipaWebhookCause(String event, String actor, String ref, String org, String project) {
        this.event = event;
        this.actor = actor;
        this.ref = ref;
        this.org = org;
        this.project = project;
    }

    public String getEvent() {
        return event;
    }

    public String getActor() {
        return actor;
    }

    public String getRef() {
        return ref;
    }

    public String getOrg() {
        return org;
    }

    public String getProject() {
        return project;
    }

    @Override
    public String getShortDescription() {
        StringBuilder sb = new StringBuilder("Started by Nipa ").append(event);
        if (ref != null && !ref.isEmpty()) {
            sb.append(" on ").append(ref);
        }
        if (actor != null && !actor.isEmpty()) {
            sb.append(" by ").append(actor);
        }
        return sb.append(" (").append(org).append('/').append(project).append(')').toString();
    }

    @Override
    public boolean equals(Object o) {
        return o instanceof NipaWebhookCause c
                && Objects.equals(event, c.event)
                && Objects.equals(actor, c.actor)
                && Objects.equals(ref, c.ref)
                && Objects.equals(org, c.org)
                && Objects.equals(project, c.project);
    }

    @Override
    public int hashCode() {
        return Objects.hash(event, actor, ref, org, project);
    }
}
