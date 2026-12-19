package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.Extension;
import hudson.Util;
import hudson.model.Item;
import hudson.model.Job;
import hudson.triggers.Trigger;
import hudson.triggers.TriggerDescriptor;
import hudson.util.FormValidation;
import hudson.util.ListBoxModel;
import java.util.Arrays;
import java.util.LinkedHashSet;
import java.util.Set;
import java.util.regex.Pattern;
import java.util.regex.PatternSyntaxException;
import jenkins.model.ParameterizedJobMixIn;
import org.jenkinsci.Symbol;
import org.kohsuke.stapler.AncestorInPath;
import org.kohsuke.stapler.DataBoundConstructor;
import org.kohsuke.stapler.DataBoundSetter;
import org.kohsuke.stapler.QueryParameter;
import org.kohsuke.stapler.verb.POST;

/**
 * Opts a job into Nipa webhooks: {@code pipelineTriggers([nipa(server: 'nipa',
 * org: 'acme', project: 'game')])} or "Build when Nipa sends a webhook" in the
 * job configuration.
 */
public class NipaTrigger extends Trigger<Job<?, ?>> {
    public static final String DEFAULT_EVENTS = "push, tag.created, mr.created, mr.synchronized, mr.reopened";

    private final String org;
    private final String project;
    private String server;
    private String events = DEFAULT_EVENTS;
    private String branchRegex;

    @DataBoundConstructor
    public NipaTrigger(String org, String project) {
        this.org = Util.fixNull(org).strip();
        this.project = Util.fixNull(project).strip();
    }

    public String getOrg() {
        return org;
    }

    public String getProject() {
        return project;
    }

    public String getServer() {
        return server;
    }

    /** Server id; blank matches any configured server. */
    @DataBoundSetter
    public void setServer(String server) {
        this.server = Util.fixEmptyAndTrim(server);
    }

    public String getEvents() {
        return events;
    }

    /** Comma or space separated event names. */
    @DataBoundSetter
    public void setEvents(String events) {
        String e = Util.fixEmptyAndTrim(events);
        this.events = e == null ? DEFAULT_EVENTS : e;
    }

    public String getBranchRegex() {
        return branchRegex;
    }

    /**
     * Matched (whole string) against the pushed branch for {@code push} and the
     * target branch for {@code mr.*}; tag events ignore it. Blank matches all.
     */
    @DataBoundSetter
    public void setBranchRegex(String branchRegex) {
        this.branchRegex = Util.fixEmptyAndTrim(branchRegex);
    }

    Set<String> eventSet() {
        Set<String> set = new LinkedHashSet<>();
        Arrays.stream(events.split("[,\\s]+")).filter(s -> !s.isBlank()).forEach(set::add);
        return set;
    }

    boolean matches(String serverId, WebhookPayload p) {
        if (server != null && !server.equals(serverId)) {
            return false;
        }
        if (!org.equals(p.org()) || !project.equals(p.project()) || !eventSet().contains(p.event())) {
            return false;
        }
        if (branchRegex == null) {
            return true;
        }
        String branch = switch (p.kind()) {
            case BRANCH -> p.branch();
            case MERGE_REQUEST -> p.mrTarget();
            default -> null;
        };
        if (branch == null) {
            return true;
        }
        try {
            return Pattern.compile(branchRegex).matcher(branch).matches();
        } catch (PatternSyntaxException e) {
            return false;
        }
    }

    @Extension
    @Symbol("nipa")
    public static class DescriptorImpl extends TriggerDescriptor {
        @Override
        public boolean isApplicable(Item item) {
            return item instanceof ParameterizedJobMixIn.ParameterizedJob;
        }

        @NonNull
        @Override
        public String getDisplayName() {
            return "Build when Nipa sends a webhook";
        }

        public String getDefaultEvents() {
            return DEFAULT_EVENTS;
        }

        @POST
        public ListBoxModel doFillServerItems(@AncestorInPath Item item) {
            ListBoxModel m = new ListBoxModel();
            if (item == null || !item.hasPermission(Item.CONFIGURE)) {
                return m;
            }
            m.add("(any server)", "");
            for (NipaServer s : NipaGlobalConfiguration.get().getServers()) {
                m.add(s.getId() + " (" + s.getUrl() + ")", s.getId());
            }
            return m;
        }

        @POST
        public FormValidation doCheckBranchRegex(@AncestorInPath Item item, @QueryParameter String value) {
            if (item == null || !item.hasPermission(Item.CONFIGURE)) {
                return FormValidation.ok();
            }
            return checkRegex(value);
        }

        static FormValidation checkRegex(String value) {
            if (Util.fixEmptyAndTrim(value) == null) {
                return FormValidation.ok();
            }
            try {
                Pattern.compile(value.strip());
                return FormValidation.ok();
            } catch (PatternSyntaxException e) {
                return FormValidation.error("Invalid regular expression: " + e.getDescription());
            }
        }
    }
}
