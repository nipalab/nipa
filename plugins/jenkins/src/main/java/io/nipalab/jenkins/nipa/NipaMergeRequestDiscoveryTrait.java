package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.Extension;
import jenkins.scm.api.SCMHeadCategory;
import jenkins.scm.api.SCMSource;
import jenkins.scm.api.trait.SCMSourceContext;
import jenkins.scm.api.trait.SCMSourceTrait;
import jenkins.scm.api.trait.SCMSourceTraitDescriptor;
import jenkins.scm.impl.ChangeRequestSCMHeadCategory;
import jenkins.scm.impl.trait.Discovery;
import org.jenkinsci.Symbol;
import org.kohsuke.stapler.DataBoundConstructor;

/**
 * Discovers the project's open merge requests as {@code MR-<number>} heads,
 * built at the source branch head (Nipa has no merge ref).
 */
public class NipaMergeRequestDiscoveryTrait extends SCMSourceTrait {
    @DataBoundConstructor
    public NipaMergeRequestDiscoveryTrait() {
        // no options
    }

    @Override
    protected void decorateContext(SCMSourceContext<?, ?> context) {
        ((NipaSCMSourceContext) context).wantMergeRequests(true);
    }

    @Override
    protected boolean includeCategory(@NonNull SCMHeadCategory category) {
        return category instanceof ChangeRequestSCMHeadCategory;
    }

    @Extension
    @Discovery
    @Symbol("nipaMergeRequestDiscovery")
    public static class DescriptorImpl extends SCMSourceTraitDescriptor {
        @NonNull
        @Override
        public String getDisplayName() {
            return "Discover merge requests";
        }

        @Override
        public Class<? extends SCMSourceContext> getContextClass() {
            return NipaSCMSourceContext.class;
        }

        @Override
        public Class<? extends SCMSource> getSourceClass() {
            return NipaSCMSource.class;
        }
    }
}
