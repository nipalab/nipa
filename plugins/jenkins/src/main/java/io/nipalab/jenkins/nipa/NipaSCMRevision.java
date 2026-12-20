package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.NonNull;
import java.io.Serial;
import java.util.Objects;
import jenkins.scm.api.SCMHead;
import jenkins.scm.api.SCMRevision;

/**
 * A head at one Nipa commit (base36 commit id). For a merge request it is the
 * source branch head: Nipa has no merge ref.
 */
public class NipaSCMRevision extends SCMRevision {
    @Serial
    private static final long serialVersionUID = 1L;

    private final String commitId;

    public NipaSCMRevision(@NonNull SCMHead head, @NonNull String commitId) {
        super(head);
        this.commitId = commitId;
    }

    @NonNull
    public String getCommitId() {
        return commitId;
    }

    @Override
    public boolean equals(Object o) {
        return o instanceof NipaSCMRevision r && getHead().equals(r.getHead()) && commitId.equals(r.commitId);
    }

    @Override
    public int hashCode() {
        return Objects.hash(getHead(), commitId);
    }

    @Override
    public String toString() {
        return commitId;
    }
}
