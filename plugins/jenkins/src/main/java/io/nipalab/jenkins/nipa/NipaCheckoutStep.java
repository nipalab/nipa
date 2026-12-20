package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.EnvVars;
import hudson.Extension;
import hudson.FilePath;
import hudson.Launcher;
import hudson.Util;
import hudson.model.Item;
import hudson.model.Run;
import hudson.model.TaskListener;
import hudson.util.ListBoxModel;
import java.io.Serial;
import java.util.HashMap;
import java.util.Map;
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
 * {@code nipaCheckout()} clones or updates a Nipa project in the workspace with
 * the {@code nipa} CLI, authenticated by the configured project's service
 * token. Everything defaults to the {@code NIPA_*} variables of the webhook that
 * started the build. Returns {@code [dir:, branch:, tag:, commit:]} and sets
 * {@code NIPA_CHECKOUT_DIR}/{@code _BRANCH}/{@code _TAG}/{@code _COMMIT}.
 */
public class NipaCheckoutStep extends Step {
    private final NipaCheckout spec = new NipaCheckout();

    @DataBoundConstructor
    public NipaCheckoutStep() {
        // every parameter is optional
    }

    public String getServer() {
        return spec.server;
    }

    @DataBoundSetter
    public void setServer(String server) {
        spec.server = Util.fixEmptyAndTrim(server);
    }

    public String getOrg() {
        return spec.org;
    }

    @DataBoundSetter
    public void setOrg(String org) {
        spec.org = Util.fixEmptyAndTrim(org);
    }

    public String getProject() {
        return spec.project;
    }

    @DataBoundSetter
    public void setProject(String project) {
        spec.project = Util.fixEmptyAndTrim(project);
    }

    public String getBranch() {
        return spec.branch;
    }

    @DataBoundSetter
    public void setBranch(String branch) {
        spec.branch = Util.fixEmptyAndTrim(branch);
    }

    public String getTag() {
        return spec.tag;
    }

    @DataBoundSetter
    public void setTag(String tag) {
        spec.tag = Util.fixEmptyAndTrim(tag);
    }

    public String getCommit() {
        return spec.commit;
    }

    @DataBoundSetter
    public void setCommit(String commit) {
        spec.commit = Util.fixEmptyAndTrim(commit);
    }

    public String getDir() {
        return spec.dir;
    }

    @DataBoundSetter
    public void setDir(String dir) {
        spec.dir = Util.fixEmptyAndTrim(dir);
    }

    public String getSparse() {
        return spec.sparse;
    }

    /** Comma, space or newline separated path prefixes; applied when cloning only. */
    @DataBoundSetter
    public void setSparse(String sparse) {
        spec.sparse = Util.fixEmptyAndTrim(sparse);
    }

    public String getTool() {
        return spec.tool;
    }

    @DataBoundSetter
    public void setTool(String tool) {
        spec.tool = Util.fixEmptyAndTrim(tool);
    }

    public boolean isClean() {
        return spec.clean;
    }

    @DataBoundSetter
    public void setClean(boolean clean) {
        spec.clean = clean;
    }

    NipaCheckout spec() {
        return spec;
    }

    @Override
    public StepExecution start(StepContext context) {
        return new Execution(this, context);
    }

    static final class Execution extends SynchronousNonBlockingStepExecution<Map<String, String>> {
        @Serial
        private static final long serialVersionUID = 1L;

        private final transient NipaCheckoutStep step;

        Execution(NipaCheckoutStep step, StepContext context) {
            super(context);
            this.step = step;
        }

        @Override
        protected Map<String, String> run() throws Exception {
            StepContext c = getContext();
            Run<?, ?> run = c.get(Run.class);
            NipaCheckout spec = step.spec();
            Map<String, String> env = spec.perform(run, c.get(FilePath.class), c.get(EnvVars.class),
                    c.get(Launcher.class), c.get(TaskListener.class));
            run.addOrReplaceAction(new NipaCheckoutAction(env, spec.projectUrl));
            HashMap<String, String> result = new HashMap<>();
            result.put("dir", env.get(NipaCheckout.ENV_DIR));
            result.put("branch", env.get(NipaCheckout.ENV_BRANCH));
            result.put("tag", env.get(NipaCheckout.ENV_TAG));
            result.put("commit", env.get(NipaCheckout.ENV_COMMIT));
            return result;
        }
    }

    @Extension
    @Symbol("nipaCheckout")
    public static class DescriptorImpl extends StepDescriptor {
        @Override
        public Set<? extends Class<?>> getRequiredContext() {
            return Set.of(Run.class, FilePath.class, Launcher.class, TaskListener.class, EnvVars.class);
        }

        @Override
        public String getFunctionName() {
            return "nipaCheckout";
        }

        @NonNull
        @Override
        public String getDisplayName() {
            return "Check out a Nipa project";
        }

        @POST
        public ListBoxModel doFillServerItems(@AncestorInPath Item item) {
            return serverItems(item);
        }

        @POST
        public ListBoxModel doFillToolItems(@AncestorInPath Item item) {
            return toolItems(item);
        }
    }

    static ListBoxModel serverItems(Item item) {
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

    static ListBoxModel toolItems(Item item) {
        ListBoxModel m = new ListBoxModel();
        m.add("(the only Nipa CLI installation, else nipa on PATH)", "");
        if (item == null || !item.hasPermission(Item.CONFIGURE)) {
            return m;
        }
        for (NipaInstallation i : NipaInstallation.installations()) {
            m.add(i.getName(), i.getName());
        }
        return m;
    }
}
