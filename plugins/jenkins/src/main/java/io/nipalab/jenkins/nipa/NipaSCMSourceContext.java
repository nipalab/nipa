package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.model.TaskListener;
import jenkins.scm.api.SCMHeadObserver;
import jenkins.scm.api.SCMSource;
import jenkins.scm.api.SCMSourceCriteria;
import jenkins.scm.api.trait.SCMSourceContext;

/** What the traits of a {@link NipaSCMSource} ask it to discover. */
public class NipaSCMSourceContext extends SCMSourceContext<NipaSCMSourceContext, NipaSCMSourceRequest> {
    private boolean wantBranches;
    private boolean wantTags;
    private boolean wantMergeRequests;
    private boolean wantMergeRequestSources;

    public NipaSCMSourceContext(@CheckForNull SCMSourceCriteria criteria, @NonNull SCMHeadObserver observer) {
        super(criteria, observer);
    }

    public boolean wantBranches() {
        return wantBranches;
    }

    public boolean wantTags() {
        return wantTags;
    }

    public boolean wantMergeRequests() {
        return wantMergeRequests;
    }

    /** The open merge requests are needed to filter branches (even when MRs are not discovered). */
    public boolean wantMergeRequestSources() {
        return wantMergeRequestSources;
    }

    @NonNull
    public NipaSCMSourceContext wantBranches(boolean include) {
        wantBranches |= include;
        return this;
    }

    @NonNull
    public NipaSCMSourceContext wantTags(boolean include) {
        wantTags |= include;
        return this;
    }

    @NonNull
    public NipaSCMSourceContext wantMergeRequests(boolean include) {
        wantMergeRequests |= include;
        return this;
    }

    @NonNull
    public NipaSCMSourceContext wantMergeRequestSources(boolean include) {
        wantMergeRequestSources |= include;
        return this;
    }

    @NonNull
    @Override
    public NipaSCMSourceRequest newRequest(@NonNull SCMSource source, @CheckForNull TaskListener listener) {
        return new NipaSCMSourceRequest(source, this, listener);
    }
}
