package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import java.io.Serial;
import jenkins.scm.api.SCMHead;
import jenkins.scm.api.SCMHeadOrigin;
import jenkins.scm.api.mixin.ChangeRequestCheckoutStrategy;
import jenkins.scm.api.mixin.ChangeRequestSCMHead2;

/**
 * An open Nipa merge request, named {@code MR-<number>}. Nipa has no forks and
 * no merge ref, so the origin is always the project itself and the build
 * checks out the source branch head ({@link ChangeRequestCheckoutStrategy#HEAD}).
 */
public class NipaMergeRequestSCMHead extends SCMHead implements ChangeRequestSCMHead2 {
    @Serial
    private static final long serialVersionUID = 1L;
    static final String PREFIX = "MR-";

    private final long number;
    private final String sourceBranch;
    private final NipaBranchSCMHead target;
    @CheckForNull
    private final String title;

    public NipaMergeRequestSCMHead(long number, @NonNull String sourceBranch, @NonNull String targetBranch,
            @CheckForNull String title) {
        super(PREFIX + number);
        this.number = number;
        this.sourceBranch = sourceBranch;
        this.target = new NipaBranchSCMHead(targetBranch);
        this.title = title;
    }

    /** The number of {@code MR-<n>}, or 0 when the name is not one. */
    static long parseNumber(String name) {
        if (name == null || !name.startsWith(PREFIX)) {
            return 0;
        }
        try {
            long n = Long.parseLong(name.substring(PREFIX.length()));
            return n > 0 ? n : 0;
        } catch (NumberFormatException e) {
            return 0;
        }
    }

    public long getNumber() {
        return number;
    }

    public String getSourceBranch() {
        return sourceBranch;
    }

    @CheckForNull
    public String getTitle() {
        return title;
    }

    @NonNull
    @Override
    public String getId() {
        return Long.toString(number);
    }

    @NonNull
    @Override
    public SCMHead getTarget() {
        return target;
    }

    @NonNull
    @Override
    public ChangeRequestCheckoutStrategy getCheckoutStrategy() {
        return ChangeRequestCheckoutStrategy.HEAD;
    }

    @NonNull
    @Override
    public String getOriginName() {
        return sourceBranch;
    }

    @NonNull
    @Override
    public SCMHeadOrigin getOrigin() {
        return SCMHeadOrigin.DEFAULT;
    }

    @Override
    public String getPronoun() {
        return "Merge Request";
    }
}
