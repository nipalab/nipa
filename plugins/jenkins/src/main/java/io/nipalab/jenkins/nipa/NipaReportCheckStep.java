package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.AbortException;
import hudson.EnvVars;
import hudson.Extension;
import hudson.Util;
import hudson.model.Item;
import hudson.model.TaskListener;
import hudson.util.ListBoxModel;
import java.io.Serial;
import java.util.List;
import java.util.Locale;
import java.util.Set;
import org.jenkinsci.Symbol;
import org.jenkinsci.plugins.workflow.steps.Step;
import org.jenkinsci.plugins.workflow.steps.StepContext;
import org.jenkinsci.plugins.workflow.steps.StepDescriptor;
import org.jenkinsci.plugins.workflow.steps.StepExecution;
import org.jenkinsci.plugins.workflow.steps.SynchronousNonBlockingStepExecution;
import org.kohsuke.stapler.AncestorInPath;
import org.kohsuke.stapler.DataBoundConstructor;
import org.kohsuke.stapler.DataBoundSetter;
import org.kohsuke.stapler.verb.POST;

/**
 * {@code nipaReportCheck state: 'success'} reports a merge request status check.
 * Everything but {@code state} defaults to the {@code NIPA_*} variables of the
 * webhook that started the build ({@code detailsUrl} to {@code BUILD_URL}).
 */
public class NipaReportCheckStep extends Step {
    static final Set<String> STATES = Set.of("pending", "success", "failed");

    private final String state;
    private String server;
    private String org;
    private String project;
    private int mr;
    private String name = "jenkins";
    private String headCommit;
    private String detailsUrl;

    @DataBoundConstructor
    public NipaReportCheckStep(String state) {
        this.state = Util.fixNull(state).strip().toLowerCase(Locale.ROOT);
    }

    public String getState() {
        return state;
    }

    public String getServer() {
        return server;
    }

    @DataBoundSetter
    public void setServer(String server) {
        this.server = Util.fixEmptyAndTrim(server);
    }

    public String getOrg() {
        return org;
    }

    @DataBoundSetter
    public void setOrg(String org) {
        this.org = Util.fixEmptyAndTrim(org);
    }

    public String getProject() {
        return project;
    }

    @DataBoundSetter
    public void setProject(String project) {
        this.project = Util.fixEmptyAndTrim(project);
    }

    public int getMr() {
        return mr;
    }

    @DataBoundSetter
    public void setMr(int mr) {
        this.mr = mr;
    }

    public String getName() {
        return name;
    }

    @DataBoundSetter
    public void setName(String name) {
        String n = Util.fixEmptyAndTrim(name);
        this.name = n == null ? "jenkins" : n;
    }

    public String getHeadCommit() {
        return headCommit;
    }

    @DataBoundSetter
    public void setHeadCommit(String headCommit) {
        this.headCommit = Util.fixEmptyAndTrim(headCommit);
    }

    public String getDetailsUrl() {
        return detailsUrl;
    }

    @DataBoundSetter
    public void setDetailsUrl(String detailsUrl) {
        this.detailsUrl = Util.fixEmptyAndTrim(detailsUrl);
    }

    @Override
    public StepExecution start(StepContext context) {
        return new Execution(this, context);
    }

    static final class Execution extends SynchronousNonBlockingStepExecution<Void> {
        @Serial
        private static final long serialVersionUID = 1L;

        private final transient NipaReportCheckStep step;

        Execution(NipaReportCheckStep step, StepContext context) {
            super(context);
            this.step = step;
        }

        @Override
        protected Void run() throws Exception {
            TaskListener listener = getContext().get(TaskListener.class);
            EnvVars env = getContext().get(EnvVars.class);
            if (!STATES.contains(step.state)) {
                throw new AbortException("nipaReportCheck: state must be pending, success or failed, not '" + step.state + "'");
            }
            String serverId = pick(step.server, env.get("NIPA_SERVER"));
            NipaGlobalConfiguration config = NipaGlobalConfiguration.get();
            if (serverId != null && config.findServer(serverId) == null) {
                throw new AbortException("nipaReportCheck: no Nipa server with id '" + serverId + "'");
            }
            String org = required("org", pick(step.org, env.get("NIPA_ORG")));
            String project = required("project", pick(step.project, env.get("NIPA_PROJECT")));
            NipaBinding binding = binding(config, serverId, org, project);
            long mr = step.mr > 0 ? step.mr : parseMr(env.get("NIPA_MR_NUMBER"));
            String head = required("headCommit", pick(step.headCommit, env.get("NIPA_HEAD_COMMIT")));
            String details = pick(step.detailsUrl, env.get("BUILD_URL"));

            NipaModels.CheckRequest request = new NipaModels.CheckRequest(step.name, step.state, details, head);
            try {
                binding.client().reportCheck(org, project, mr, request);
                listener.getLogger().printf("Nipa: reported check '%s' = %s on %s/%s !%d at %s%n",
                        step.name, step.state, org, project, mr, head);
            } catch (NipaApiException e) {
                if (e.isConflict()) {
                    listener.getLogger().printf(
                            "WARNING: Nipa did not record check '%s' for %s/%s !%d: the source branch moved past %s (%s)%n",
                            step.name, org, project, mr, head, e.getMessage());
                    return null;
                }
                throw new AbortException(e.getMessage());
            }
            return null;
        }

        /** The configured project the token comes from; with no server id, it must be unambiguous. */
        static NipaBinding binding(NipaGlobalConfiguration config, String serverId, String org, String project)
                throws AbortException {
            List<NipaBinding> found = config.bindings(serverId, org, project);
            if (found.isEmpty()) {
                throw new AbortException("nipaReportCheck: no Nipa project " + org + "/" + project + " is configured"
                        + (serverId == null ? "" : " under server '" + serverId + "'")
                        + " (Manage Jenkins → System → Nipa)");
            }
            if (found.size() > 1) {
                StringBuilder ids = new StringBuilder();
                for (NipaBinding b : found) {
                    ids.append(ids.length() == 0 ? "" : ", ").append(b.serverId());
                }
                throw new AbortException("nipaReportCheck: " + org + "/" + project
                        + " is configured on several Nipa servers (" + ids + "); set server:");
            }
            return found.get(0);
        }

        private static String pick(String explicit, String fromEnv) {
            return explicit != null ? explicit : Util.fixEmptyAndTrim(fromEnv);
        }

        private static String required(String what, String value) throws AbortException {
            if (value == null) {
                throw new AbortException("nipaReportCheck: " + what + " is not set and the build has no NIPA_* value for it");
            }
            return value;
        }

        private static long parseMr(String value) throws AbortException {
            try {
                long n = Long.parseLong(Util.fixNull(value).strip());
                if (n > 0) {
                    return n;
                }
            } catch (NumberFormatException e) {
                // reported below
            }
            throw new AbortException("nipaReportCheck: mr is not set and the build was not started by a merge request event");
        }
    }

    @Extension
    @Symbol("nipaReportCheck")
    public static class DescriptorImpl extends StepDescriptor {
        @Override
        public Set<? extends Class<?>> getRequiredContext() {
            return Set.of(TaskListener.class, EnvVars.class);
        }

        @Override
        public String getFunctionName() {
            return "nipaReportCheck";
        }

        @NonNull
        @Override
        public String getDisplayName() {
            return "Report a Nipa merge request check";
        }

        public ListBoxModel doFillStateItems() {
            ListBoxModel m = new ListBoxModel();
            m.add("success");
            m.add("failed");
            m.add("pending");
            return m;
        }

        @POST
        public ListBoxModel doFillServerItems(@AncestorInPath Item item) {
            ListBoxModel m = new ListBoxModel();
            m.add("(from NIPA_SERVER or the only server with this project)", "");
            if (item == null || !item.hasPermission(Item.CONFIGURE)) {
                return m;
            }
            for (NipaServer s : NipaGlobalConfiguration.get().getServers()) {
                m.add(s.getId(), s.getId());
            }
            return m;
        }
    }
}
