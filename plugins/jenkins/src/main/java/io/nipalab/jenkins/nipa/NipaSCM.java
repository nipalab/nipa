package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.AbortException;
import hudson.EnvVars;
import hudson.Extension;
import hudson.FilePath;
import hudson.Launcher;
import hudson.Util;
import hudson.model.Computer;
import hudson.model.Job;
import hudson.model.Run;
import hudson.model.TaskListener;
import hudson.scm.ChangeLogParser;
import hudson.scm.PollingResult;
import hudson.scm.SCM;
import hudson.scm.SCMDescriptor;
import hudson.scm.SCMRevisionState;
import java.io.File;
import java.io.IOException;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import jenkins.scm.api.SCMHead;
import org.kohsuke.stapler.DataBoundConstructor;
import org.kohsuke.stapler.DataBoundSetter;

/**
 * The {@code scm} of a Multibranch build on a {@link NipaSCMSource}: {@code
 * checkout scm} runs {@link NipaCheckout} (the {@code nipa} CLI on the agent)
 * for the head's branch pinned to the built commit, the MR source branch
 * pinned to the built commit, or the tag. The changelog lists the commits
 * since the previous build of the job ({@link NipaChangeLog}); no polling.
 */
public class NipaSCM extends SCM {
    static final String WHO = "checkout scm (Nipa)";

    private final String org;
    private final String project;
    @CheckForNull
    private String server;
    @CheckForNull
    private String branch;
    @CheckForNull
    private String tag;
    @CheckForNull
    private String commit;
    private long mergeRequest;
    @CheckForNull
    private String mergeRequestTarget;

    @DataBoundConstructor
    public NipaSCM(String org, String project) {
        this.org = Util.fixNull(org).strip();
        this.project = Util.fixNull(project).strip();
    }

    public String getOrg() {
        return org;
    }

    public String getProject() {
        return project;
    }

    @CheckForNull
    public String getServer() {
        return server;
    }

    @DataBoundSetter
    public void setServer(@CheckForNull String server) {
        this.server = Util.fixEmptyAndTrim(server);
    }

    @CheckForNull
    public String getBranch() {
        return branch;
    }

    /** The branch, or the merge request's source branch. */
    @DataBoundSetter
    public void setBranch(@CheckForNull String branch) {
        this.branch = Util.fixEmptyAndTrim(branch);
    }

    @CheckForNull
    public String getTag() {
        return tag;
    }

    @DataBoundSetter
    public void setTag(@CheckForNull String tag) {
        this.tag = Util.fixEmptyAndTrim(tag);
    }

    @CheckForNull
    public String getCommit() {
        return commit;
    }

    /** The commit the branch is pinned to (the built revision). */
    @DataBoundSetter
    public void setCommit(@CheckForNull String commit) {
        this.commit = Util.fixEmptyAndTrim(commit);
    }

    public long getMergeRequest() {
        return mergeRequest;
    }

    @DataBoundSetter
    public void setMergeRequest(long mergeRequest) {
        this.mergeRequest = Math.max(0, mergeRequest);
    }

    @CheckForNull
    public String getMergeRequestTarget() {
        return mergeRequestTarget;
    }

    @DataBoundSetter
    public void setMergeRequestTarget(@CheckForNull String mergeRequestTarget) {
        this.mergeRequestTarget = Util.fixEmptyAndTrim(mergeRequestTarget);
    }

    @NonNull
    NipaBinding binding() throws AbortException {
        return NipaGlobalConfiguration.get().resolveBinding(WHO, server, org, project);
    }

    /** The head this SCM checks out. */
    @NonNull
    SCMHead head() {
        if (tag != null) {
            return new NipaTagSCMHead(tag, 0L);
        }
        if (mergeRequest > 0) {
            return new NipaMergeRequestSCMHead(mergeRequest, Util.fixNull(branch), Util.fixNull(mergeRequestTarget), null);
        }
        return new NipaBranchSCMHead(Util.fixNull(branch));
    }

    /** The pinned commit, else the current commit of the tag or branch over REST (null when gone). */
    @CheckForNull
    String resolveCommit() throws IOException, InterruptedException {
        if (commit != null) {
            return commit;
        }
        NipaApiClient client = binding().client();
        if (tag != null) {
            NipaModels.Tag t = NipaSCMSource.notFoundAsNull(() -> client.getTag(org, project, tag));
            return t == null ? null : Util.fixEmptyAndTrim(t.commitId());
        }
        if (branch == null) {
            return null;
        }
        return NipaSCMSource.notFoundAsNull(() -> client.getBranchHead(org, project, branch));
    }

    /** {@code NIPA_*} for a build of this head, in the shape the webhook trigger uses. */
    @NonNull
    Map<String, String> environment() {
        String serverId;
        try {
            serverId = binding().serverId();
        } catch (AbortException e) {
            serverId = Util.fixNull(server);
        }
        Map<String, String> env = new LinkedHashMap<>();
        env.put("NIPA_SERVER", serverId);
        env.put("NIPA_ORG", org);
        env.put("NIPA_PROJECT", project);
        env.put("NIPA_BRANCH", tag == null ? Util.fixNull(branch) : "");
        env.put("NIPA_TAG", Util.fixNull(tag));
        env.put("NIPA_MR_NUMBER", mergeRequest > 0 ? Long.toString(mergeRequest) : "");
        env.put("NIPA_MR_SOURCE", mergeRequest > 0 ? Util.fixNull(branch) : "");
        env.put("NIPA_MR_TARGET", mergeRequest > 0 ? Util.fixNull(mergeRequestTarget) : "");
        env.put("NIPA_HEAD_COMMIT", Util.fixNull(commit));
        return env;
    }

    @Override
    public void buildEnvironment(@NonNull Run<?, ?> build, @NonNull Map<String, String> env) {
        env.putAll(environment());
        NipaCheckoutAction done = build.getAction(NipaCheckoutAction.class);
        if (done != null) {
            env.putAll(done.getValues());
        }
    }

    @Override
    public void checkout(@NonNull Run<?, ?> build, @NonNull Launcher launcher, @NonNull FilePath workspace,
            @NonNull TaskListener listener, @CheckForNull File changelogFile, @CheckForNull SCMRevisionState baseline)
            throws IOException, InterruptedException {
        NipaCheckout co = new NipaCheckout();
        co.server = server;
        co.org = org;
        co.project = project;
        co.fixedRef = tag != null
                ? new NipaCheckout.Ref(null, tag, null)
                : new NipaCheckout.Ref(branch, null, commit);
        Map<String, String> values = co.perform(build, workspace, checkoutEnvironment(build, workspace, listener),
                launcher, listener);
        build.addOrReplaceAction(new NipaCheckoutAction(values, co.projectUrl));
        if (changelogFile != null) {
            NipaChangeLog.write(changelogFile, changelog(build, listener));
        }
    }

    /** The commits since the previous build; empty (with a log line) when they cannot be read. */
    private List<NipaChangeLogSet.Record> changelog(Run<?, ?> build, TaskListener listener)
            throws InterruptedException {
        try {
            String built = resolveCommit();
            if (built == null) {
                return List.of();
            }
            // a tag's history is read from the default branch's endpoint: only start= matters
            return NipaChangeLog.compute(binding().client(), org, project, tag == null ? branch : null, built,
                    NipaChangeLog.previousCommit(build), listener);
        } catch (IOException e) {
            listener.getLogger().println("Nipa: no changelog: " + e.getMessage());
            return List.of();
        }
    }

    /**
     * The build's environment, with the agent's own {@code PATH} when the build
     * has none (a Pipeline step thread has no executor computer), so a
     * {@code nipa} on the agent's {@code PATH} is found.
     */
    static EnvVars checkoutEnvironment(Run<?, ?> build, FilePath workspace, TaskListener listener)
            throws IOException, InterruptedException {
        EnvVars env = new EnvVars();
        Computer computer = workspace.toComputer();
        if (computer != null) {
            String path = computer.getEnvironment().get("PATH");
            if (path != null) {
                env.put("PATH", path);
            }
        }
        env.overrideAll(build.getEnvironment(listener));
        return env;
    }

    @Override
    public ChangeLogParser createChangeLogParser() {
        return new NipaChangeLogParser();
    }

    /** Commit links into the Nipa web UI; null when the project is not configured (any more). */
    @CheckForNull
    @Override
    public NipaRepositoryBrowser getBrowser() {
        String url = NipaWebLinks.configured(server, org, project);
        return url == null ? null : new NipaRepositoryBrowser(url);
    }

    @Override
    public SCMRevisionState calcRevisionsFromBuild(@NonNull Run<?, ?> build, @CheckForNull FilePath workspace,
            @CheckForNull Launcher launcher, @NonNull TaskListener listener) {
        return SCMRevisionState.NONE;
    }

    @Override
    public PollingResult compareRemoteRevisionWith(@NonNull Job<?, ?> project, @CheckForNull Launcher launcher,
            @CheckForNull FilePath workspace, @NonNull TaskListener listener, @NonNull SCMRevisionState baseline) {
        // Multibranch learns about new commits from webhooks (SCM events) and branch indexing, not polling.
        return PollingResult.NO_CHANGES;
    }

    @Override
    public boolean supportsPolling() {
        return false;
    }

    @Override
    public boolean requiresWorkspaceForPolling() {
        return false;
    }

    @NonNull
    @Override
    public String getKey() {
        String ref;
        if (tag != null) {
            ref = "tag " + tag;
        } else if (mergeRequest > 0) {
            ref = NipaMergeRequestSCMHead.PREFIX + mergeRequest;
        } else {
            ref = Util.fixNull(branch);
        }
        return "nipa " + (server == null ? "" : server + ":") + org + "/" + project + " " + ref;
    }

    @Extension
    public static class DescriptorImpl extends SCMDescriptor<NipaSCM> {
        public DescriptorImpl() {
            super(null);
        }

        @NonNull
        @Override
        public String getDisplayName() {
            return "Nipa";
        }

        /** Only created by {@link NipaSCMSource}; not offered in job configuration. */
        @Override
        public boolean isApplicable(Job project) {
            return false;
        }
    }
}
