package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.Extension;
import jenkins.scm.api.SCMHeadCategory;
import jenkins.scm.api.SCMSource;
import jenkins.scm.api.trait.SCMSourceContext;
import jenkins.scm.api.trait.SCMSourceTrait;
import jenkins.scm.api.trait.SCMSourceTraitDescriptor;
import jenkins.scm.impl.TagSCMHeadCategory;
import jenkins.scm.impl.trait.Discovery;
import org.jenkinsci.Symbol;
import org.kohsuke.stapler.DataBoundConstructor;

/**
 * Discovers the project's release tags. Branch API does not build discovered
 * tags automatically; add a build strategy for that.
 */
public class NipaTagDiscoveryTrait extends SCMSourceTrait {
    @DataBoundConstructor
    public NipaTagDiscoveryTrait() {
        // no options
    }

    @Override
    protected void decorateContext(SCMSourceContext<?, ?> context) {
        ((NipaSCMSourceContext) context).wantTags(true);
    }

    @Override
    protected boolean includeCategory(@NonNull SCMHeadCategory category) {
        return category instanceof TagSCMHeadCategory;
    }

    @Extension
    @Discovery
    @Symbol("nipaTagDiscovery")
    public static class DescriptorImpl extends SCMSourceTraitDescriptor {
        @NonNull
        @Override
        public String getDisplayName() {
            return "Discover tags";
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
