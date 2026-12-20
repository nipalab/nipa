package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.NonNull;
import java.io.Serial;
import jenkins.scm.api.SCMHead;

/** A Nipa branch discovered by {@link NipaSCMSource}. */
public class NipaBranchSCMHead extends SCMHead {
    @Serial
    private static final long serialVersionUID = 1L;

    public NipaBranchSCMHead(@NonNull String name) {
        super(name);
    }

    @Override
    public String getPronoun() {
        return "Branch";
    }
}
