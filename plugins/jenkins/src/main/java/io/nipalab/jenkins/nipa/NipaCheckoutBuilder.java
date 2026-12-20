package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.EnvVars;
import hudson.Extension;
import hudson.FilePath;
import hudson.Launcher;
import hudson.Util;
import hudson.model.AbstractProject;
import hudson.model.Item;
import hudson.model.Run;
import hudson.model.TaskListener;
import hudson.tasks.BuildStepDescriptor;
import hudson.tasks.Builder;
import hudson.util.ListBoxModel;
import java.io.IOException;
import java.util.Map;
import jenkins.tasks.SimpleBuildStep;
import org.kohsuke.stapler.AncestorInPath;
import org.kohsuke.stapler.DataBoundConstructor;
import org.kohsuke.stapler.DataBoundSetter;
import org.kohsuke.stapler.verb.POST;

/** Freestyle build step "Check out from Nipa": the same checkout as {@code nipaCheckout}. */
public class NipaCheckoutBuilder extends Builder implements SimpleBuildStep {
    private String server;
    private String org;
    private String project;
    private String branch;
    private String tag;
    private String commit;
    private String dir;
    private String sparse;
    private String tool;
    private boolean clean;

    @DataBoundConstructor
    public NipaCheckoutBuilder() {
        // every parameter is optional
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

    public String getBranch() {
        return branch;
    }

    @DataBoundSetter
    public void setBranch(String branch) {
        this.branch = Util.fixEmptyAndTrim(branch);
    }

    public String getTag() {
        return tag;
    }

    @DataBoundSetter
    public void setTag(String tag) {
        this.tag = Util.fixEmptyAndTrim(tag);
    }

    public String getCommit() {
        return commit;
    }

    @DataBoundSetter
    public void setCommit(String commit) {
        this.commit = Util.fixEmptyAndTrim(commit);
    }

    public String getDir() {
        return dir;
    }

    @DataBoundSetter
    public void setDir(String dir) {
        this.dir = Util.fixEmptyAndTrim(dir);
    }

    public String getSparse() {
        return sparse;
    }

    @DataBoundSetter
    public void setSparse(String sparse) {
        this.sparse = Util.fixEmptyAndTrim(sparse);
    }

    public String getTool() {
        return tool;
    }

    @DataBoundSetter
    public void setTool(String tool) {
        this.tool = Util.fixEmptyAndTrim(tool);
    }

    public boolean isClean() {
        return clean;
    }

    @DataBoundSetter
    public void setClean(boolean clean) {
        this.clean = clean;
    }

    @Override
    public void perform(@NonNull Run<?, ?> run, @NonNull FilePath workspace, @NonNull EnvVars env,
            @NonNull Launcher launcher, @NonNull TaskListener listener) throws InterruptedException, IOException {
        NipaCheckout spec = new NipaCheckout();
        spec.server = server;
        spec.org = org;
        spec.project = project;
        spec.branch = Util.fixEmptyAndTrim(env.expand(branch));
        spec.tag = Util.fixEmptyAndTrim(env.expand(tag));
        spec.commit = Util.fixEmptyAndTrim(env.expand(commit));
        spec.dir = Util.fixEmptyAndTrim(env.expand(dir));
        spec.sparse = sparse;
        spec.tool = tool;
        spec.clean = clean;
        Map<String, String> values = spec.perform(run, workspace, env, launcher, listener);
        run.addOrReplaceAction(new NipaCheckoutAction(values, spec.projectUrl));
    }

    @Extension
    public static class DescriptorImpl extends BuildStepDescriptor<Builder> {
        @NonNull
        @Override
        public String getDisplayName() {
            return "Check out from Nipa";
        }

        @Override
        @SuppressWarnings("rawtypes")
        public boolean isApplicable(Class<? extends AbstractProject> jobType) {
            return true;
        }

        @POST
        public ListBoxModel doFillServerItems(@AncestorInPath Item item) {
            return NipaCheckoutStep.serverItems(item);
        }

        @POST
        public ListBoxModel doFillToolItems(@AncestorInPath Item item) {
            return NipaCheckoutStep.toolItems(item);
        }
    }
}
