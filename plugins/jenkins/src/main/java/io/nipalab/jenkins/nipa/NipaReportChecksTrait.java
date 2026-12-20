package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.Extension;
import hudson.Util;
import hudson.util.FormValidation;
import jenkins.scm.api.SCMSource;
import jenkins.scm.api.trait.SCMSourceContext;
import jenkins.scm.api.trait.SCMSourceTrait;
import jenkins.scm.api.trait.SCMSourceTraitDescriptor;
import org.jenkinsci.Symbol;
import org.kohsuke.stapler.DataBoundConstructor;
import org.kohsuke.stapler.DataBoundSetter;
import org.kohsuke.stapler.QueryParameter;

/**
 * Reports a status check on the merge request for every build of an
 * {@code MR-<n>} job: {@code pending} when the build starts, {@code success}
 * or {@code failed} when it completes ({@link NipaAutoChecks}). Part of the
 * default traits; removing it turns automatic checks off.
 */
public class NipaReportChecksTrait extends SCMSourceTrait {
    static final String DEFAULT_NAME = "jenkins";

    private String checkName = DEFAULT_NAME;

    @DataBoundConstructor
    public NipaReportChecksTrait() {
        // checkName defaults to "jenkins"
    }

    @NonNull
    public String getCheckName() {
        return checkName == null ? DEFAULT_NAME : checkName;
    }

    /** The check's name on the merge request; blank means {@value #DEFAULT_NAME}. */
    @DataBoundSetter
    public void setCheckName(String checkName) {
        String n = Util.fixEmptyAndTrim(checkName);
        this.checkName = n == null ? DEFAULT_NAME : n;
    }

    @Override
    protected void decorateContext(SCMSourceContext<?, ?> context) {
        // reporting happens around builds, not during discovery
    }

    @Extension
    @Symbol("nipaReportChecks")
    public static class DescriptorImpl extends SCMSourceTraitDescriptor {
        @NonNull
        @Override
        public String getDisplayName() {
            return "Report merge request checks";
        }

        @Override
        public Class<? extends SCMSourceContext> getContextClass() {
            return NipaSCMSourceContext.class;
        }

        @Override
        public Class<? extends SCMSource> getSourceClass() {
            return NipaSCMSource.class;
        }

        public FormValidation doCheckCheckName(@QueryParameter String value) {
            return Util.fixEmptyAndTrim(value) == null
                    ? FormValidation.warning("Empty: the check is named '" + DEFAULT_NAME + "'")
                    : FormValidation.ok();
        }
    }
}
