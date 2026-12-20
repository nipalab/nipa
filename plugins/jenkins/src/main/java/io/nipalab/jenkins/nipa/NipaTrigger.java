package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.Extension;
import hudson.Util;
import hudson.model.Item;
import hudson.model.Job;
import hudson.triggers.Trigger;
import hudson.triggers.TriggerDescriptor;
import hudson.util.FormValidation;
import hudson.util.ListBoxModel;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;
import java.util.TreeSet;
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
    private String tagRegex;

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

    public String getTagRegex() {
        return tagRegex;
    }

    /**
     * Matched (whole string) against the tag name for {@code tag.*} events;
     * branch and merge request events ignore it. Blank matches all.
     */
    @DataBoundSetter
    public void setTagRegex(String tagRegex) {
        this.tagRegex = Util.fixEmptyAndTrim(tagRegex);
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
        // Branches and tags are separate namespaces, so each has its own filter.
        return switch (p.kind()) {
            case BRANCH -> wholeMatch(branchRegex, p.branch());
            case MERGE_REQUEST -> wholeMatch(branchRegex, p.mrTarget());
            case TAG -> wholeMatch(tagRegex, p.tag());
            default -> true;
        };
    }

    /** Blank regex or missing value matches; an invalid regex matches nothing. */
    private static boolean wholeMatch(String regex, String value) {
        if (regex == null || value == null) {
            return true;
        }
        try {
            return Pattern.compile(regex).matcher(value).matches();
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

        /**
         * Organizations of the projects configured under the selected server
         * (every server for "any server"). The job's saved value is kept even
         * when it is no longer configured, so saving the form never drops it.
         */
        @POST
        public ListBoxModel doFillOrgItems(@AncestorInPath Item item, @QueryParameter String server) {
            if (item == null || !item.hasPermission(Item.CONFIGURE)) {
                return new ListBoxModel();
            }
            NipaTrigger current = currentTrigger(item);
            return orgItems(server, current == null ? null : current.getOrg());
        }

        /** Projects configured for the selected server and organization. */
        @POST
        public ListBoxModel doFillProjectItems(
                @AncestorInPath Item item, @QueryParameter String server, @QueryParameter String org) {
            if (item == null || !item.hasPermission(Item.CONFIGURE)) {
                return new ListBoxModel();
            }
            NipaTrigger current = currentTrigger(item);
            return projectItems(server, org, current == null ? null : current.getOrg(),
                    current == null ? null : current.getProject());
        }

        /**
         * Organizations of the projects configured under the selected server
         * (every server for "any server"). The saved value is kept even when it
         * is no longer configured, so saving the form never drops it. Shared with
         * {@link NipaSCMSource}.
         */
        static ListBoxModel orgItems(@CheckForNull String server, @CheckForNull String currentOrg) {
            ListBoxModel m = new ListBoxModel();
            Set<String> orgs = new TreeSet<>();
            for (NipaProject p : configuredProjects(server)) {
                orgs.add(p.getOrg());
            }
            orgs.forEach(o -> m.add(o, o));
            keepCurrent(m, currentOrg);
            return m;
        }

        /** Projects configured for the selected server and organization (plus the saved one). */
        static ListBoxModel projectItems(@CheckForNull String server, @CheckForNull String org,
                @CheckForNull String currentOrg, @CheckForNull String currentProject) {
            ListBoxModel m = new ListBoxModel();
            String o = Util.fixEmptyAndTrim(org);
            if (o == null) {
                return m;
            }
            Set<String> projects = new TreeSet<>();
            for (NipaProject p : configuredProjects(server)) {
                if (o.equals(p.getOrg())) {
                    projects.add(p.getProject());
                }
            }
            projects.forEach(p -> m.add(p, p));
            if (o.equals(currentOrg)) {
                keepCurrent(m, currentProject);
            }
            return m;
        }

        /** Projects of the server with this id, or of every server when blank. */
        static List<NipaProject> configuredProjects(@CheckForNull String server) {
            String sid = Util.fixEmptyAndTrim(server);
            List<NipaProject> out = new ArrayList<>();
            for (NipaServer s : NipaGlobalConfiguration.get().getServers()) {
                if (sid == null || sid.equals(s.getId())) {
                    out.addAll(s.getProjects());
                }
            }
            return out;
        }

        @CheckForNull
        static NipaTrigger currentTrigger(Item item) {
            if (item instanceof ParameterizedJobMixIn.ParameterizedJob<?, ?> job) {
                for (Object t : job.getTriggers().values()) {
                    if (t instanceof NipaTrigger nt) {
                        return nt;
                    }
                }
            }
            return null;
        }

        /** Appends a saved value that is not (or no longer) configured, labelled as such. */
        static void keepCurrent(ListBoxModel m, @CheckForNull String value) {
            if (Util.fixEmpty(value) == null || m.stream().anyMatch(o -> o.value.equals(value))) {
                return;
            }
            m.add(value + " (not configured)", value);
        }

        @POST
        public FormValidation doCheckOrg(@AncestorInPath Item item, @QueryParameter String value) {
            if (item == null || !item.hasPermission(Item.CONFIGURE)) {
                return FormValidation.ok();
            }
            return Util.fixEmptyAndTrim(value) == null
                    ? FormValidation.error("The organization slug is required")
                    : FormValidation.ok();
        }

        /**
         * Warns when no project binding (service token + webhook secret) exists
         * for this server/org/project: deliveries for it cannot be verified.
         */
        @POST
        public FormValidation doCheckProject(
                @AncestorInPath Item item,
                @QueryParameter String value,
                @QueryParameter String org,
                @QueryParameter String server) {
            if (item == null || !item.hasPermission(Item.CONFIGURE)) {
                return FormValidation.ok();
            }
            String p = Util.fixEmptyAndTrim(value);
            if (p == null) {
                return FormValidation.error("The project slug is required");
            }
            return checkBinding(Util.fixEmptyAndTrim(server), Util.fixEmptyAndTrim(org), p);
        }

        static FormValidation checkBinding(String server, String org, String project) {
            if (org == null) {
                return FormValidation.ok();
            }
            List<NipaBinding> bindings = NipaGlobalConfiguration.get().bindings(server, org, project);
            String where = server == null ? "" : " under server '" + server + "'";
            if (bindings.isEmpty()) {
                return FormValidation.warning("No Nipa project " + org + "/" + project + " is configured" + where
                        + " in Manage Jenkins → System → Nipa; deliveries for it will be rejected.");
            }
            // A binding only helps when its credentials resolve: without a webhook
            // secret every delivery is 401, without a token nothing is scheduled.
            boolean anySecret = false;
            for (NipaBinding b : bindings) {
                boolean secret = b.project().webhookSecret() != null;
                if (secret && b.project().token() != null) {
                    return FormValidation.ok();
                }
                anySecret |= secret;
            }
            if (!anySecret) {
                return FormValidation.warning("Nipa project " + org + "/" + project + where
                        + " has no webhook secret credential (missing or not selected) in Manage Jenkins → System → Nipa;"
                        + " deliveries for it will be rejected.");
            }
            return FormValidation.warning("Nipa project " + org + "/" + project + where
                    + " has no service token credential (missing or not selected) in Manage Jenkins → System → Nipa;"
                    + " deliveries are accepted but no build can be scheduled.");
        }

        @POST
        public FormValidation doCheckBranchRegex(@AncestorInPath Item item, @QueryParameter String value) {
            if (item == null || !item.hasPermission(Item.CONFIGURE)) {
                return FormValidation.ok();
            }
            return checkRegex(value);
        }

        @POST
        public FormValidation doCheckTagRegex(@AncestorInPath Item item, @QueryParameter String value) {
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
