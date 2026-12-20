package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.model.TaskListener;
import java.util.Collections;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import jenkins.scm.api.SCMSource;
import jenkins.scm.api.trait.SCMSourceRequest;

/**
 * One discovery pass of a {@link NipaSCMSource}. Carries the open merge
 * requests so branch filters can tell which branches are MR sources.
 */
public class NipaSCMSourceRequest extends SCMSourceRequest {
    private final boolean fetchBranches;
    private final boolean fetchTags;
    private final boolean fetchMergeRequests;
    private final boolean needMergeRequestSources;
    private List<NipaModels.MergeRequest> mergeRequests = List.of();
    private Set<String> mergeRequestSources = Set.of();

    protected NipaSCMSourceRequest(@NonNull SCMSource source, @NonNull NipaSCMSourceContext context,
            @CheckForNull TaskListener listener) {
        super(source, context, listener);
        this.fetchBranches = context.wantBranches();
        this.fetchTags = context.wantTags();
        this.fetchMergeRequests = context.wantMergeRequests();
        this.needMergeRequestSources = context.wantMergeRequestSources();
    }

    public boolean isFetchBranches() {
        return fetchBranches;
    }

    public boolean isFetchTags() {
        return fetchTags;
    }

    public boolean isFetchMergeRequests() {
        return fetchMergeRequests;
    }

    /** Whether the source must list the open merge requests for this request. */
    public boolean needsMergeRequests() {
        return fetchMergeRequests || needMergeRequestSources;
    }

    void setMergeRequests(@NonNull List<NipaModels.MergeRequest> open) {
        this.mergeRequests = List.copyOf(open);
        Set<String> sources = new HashSet<>();
        for (NipaModels.MergeRequest mr : open) {
            if (mr.sourceBranch() != null) {
                sources.add(mr.sourceBranch());
            }
        }
        this.mergeRequestSources = Collections.unmodifiableSet(sources);
    }

    @NonNull
    public List<NipaModels.MergeRequest> getMergeRequests() {
        return mergeRequests;
    }

    /** Names of the branches that are the source of an open merge request. */
    @NonNull
    public Set<String> getMergeRequestSourceBranches() {
        return mergeRequestSources;
    }
}
