package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.EnvVars;
import hudson.Extension;
import hudson.model.EnvironmentContributor;
import hudson.model.Run;
import hudson.model.TaskListener;
import jenkins.scm.api.SCMHead;
import jenkins.scm.api.SCMRevision;
import jenkins.scm.api.SCMRevisionAction;
import jenkins.scm.api.SCMSource;

/**
 * Gives builds of a Multibranch job on a {@link NipaSCMSource} the same
 * {@code NIPA_*} variables a webhook-triggered build gets ({@code NIPA_SERVER},
 * {@code NIPA_ORG}, {@code NIPA_PROJECT}, {@code NIPA_BRANCH}, {@code NIPA_TAG},
 * {@code NIPA_MR_*} and {@code NIPA_HEAD_COMMIT} = the built revision), so
 * {@code nipaReportCheck} and {@code nipaCheckout()} work unchanged.
 */
@Extension
public class NipaBranchEnvironmentContributor extends EnvironmentContributor {
    @Override
    public void buildEnvironmentFor(@NonNull Run r, @NonNull EnvVars envs, @NonNull TaskListener listener) {
        SCMSource source = SCMSource.SourceByItem.findSource(r.getParent());
        if (!(source instanceof NipaSCMSource nipa)) {
            return;
        }
        SCMHead head = SCMHead.HeadByItem.findHead(r.getParent());
        if (head == null) {
            return;
        }
        SCMRevision revision = SCMRevisionAction.getRevision(nipa, r);
        NipaSCM scm = (NipaSCM) nipa.build(head, revision);
        envs.putAll(scm.environment());
    }
}
