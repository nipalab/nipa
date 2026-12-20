package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.Extension;
import hudson.util.ListBoxModel;
import jenkins.scm.api.SCMHead;
import jenkins.scm.api.SCMHeadCategory;
import jenkins.scm.api.SCMSource;
import jenkins.scm.api.trait.SCMHeadFilter;
import jenkins.scm.api.trait.SCMSourceContext;
import jenkins.scm.api.trait.SCMSourceRequest;
import jenkins.scm.api.trait.SCMSourceTrait;
import jenkins.scm.api.trait.SCMSourceTraitDescriptor;
import jenkins.scm.impl.trait.Discovery;
import org.jenkinsci.Symbol;
import org.kohsuke.stapler.DataBoundConstructor;

/**
 * Discovers the project's branches. By default a branch that is the source of
 * an open merge request is left out (it is built as the MR job instead).
 */
public class NipaBranchDiscoveryTrait extends SCMSourceTrait {
    /** Branches that are not the source of an open merge request (default). */
    public static final int EXCLUDE_MR_BRANCHES = 1;
    /** Only branches that are the source of an open merge request. */
    public static final int ONLY_MR_BRANCHES = 2;
    /** Every branch. */
    public static final int ALL_BRANCHES = 3;

    private final int strategyId;

    @DataBoundConstructor
    public NipaBranchDiscoveryTrait(int strategyId) {
        this.strategyId = strategyId >= EXCLUDE_MR_BRANCHES && strategyId <= ALL_BRANCHES
                ? strategyId
                : EXCLUDE_MR_BRANCHES;
    }

    public int getStrategyId() {
        return strategyId;
    }

    @Override
    protected void decorateContext(SCMSourceContext<?, ?> context) {
        NipaSCMSourceContext ctx = (NipaSCMSourceContext) context;
        ctx.wantBranches(true);
        switch (strategyId) {
            case ONLY_MR_BRANCHES -> {
                ctx.wantMergeRequestSources(true);
                ctx.withFilter(new OnlyMergeRequestBranchesFilter());
            }
            case ALL_BRANCHES -> {
                // no filter
            }
            default -> {
                ctx.wantMergeRequestSources(true);
                ctx.withFilter(new ExcludeMergeRequestBranchesFilter());
            }
        }
    }

    @Override
    protected boolean includeCategory(@NonNull SCMHeadCategory category) {
        return category.isUncategorized();
    }

    /** Drops branches that are the source of an open merge request. */
    public static class ExcludeMergeRequestBranchesFilter extends SCMHeadFilter {
        @Override
        public boolean isExcluded(@NonNull SCMSourceRequest request, @NonNull SCMHead head) {
            return head instanceof NipaBranchSCMHead
                    && request instanceof NipaSCMSourceRequest r
                    && r.getMergeRequestSourceBranches().contains(head.getName());
        }
    }

    /** Keeps only branches that are the source of an open merge request. */
    public static class OnlyMergeRequestBranchesFilter extends SCMHeadFilter {
        @Override
        public boolean isExcluded(@NonNull SCMSourceRequest request, @NonNull SCMHead head) {
            return head instanceof NipaBranchSCMHead
                    && request instanceof NipaSCMSourceRequest r
                    && !r.getMergeRequestSourceBranches().contains(head.getName());
        }
    }

    @Extension
    @Discovery
    @Symbol("nipaBranchDiscovery")
    public static class DescriptorImpl extends SCMSourceTraitDescriptor {
        @NonNull
        @Override
        public String getDisplayName() {
            return "Discover branches";
        }

        @Override
        public Class<? extends SCMSourceContext> getContextClass() {
            return NipaSCMSourceContext.class;
        }

        @Override
        public Class<? extends SCMSource> getSourceClass() {
            return NipaSCMSource.class;
        }

        public ListBoxModel doFillStrategyIdItems() {
            ListBoxModel m = new ListBoxModel();
            m.add("Exclude branches that are also filed as merge requests", Integer.toString(EXCLUDE_MR_BRANCHES));
            m.add("Only branches that are also filed as merge requests", Integer.toString(ONLY_MR_BRANCHES));
            m.add("All branches", Integer.toString(ALL_BRANCHES));
            return m;
        }
    }
}
