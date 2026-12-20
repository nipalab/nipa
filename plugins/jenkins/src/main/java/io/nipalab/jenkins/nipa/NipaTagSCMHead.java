package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.NonNull;
import java.io.Serial;
import jenkins.scm.api.SCMHead;
import jenkins.scm.api.mixin.TagSCMHead;

/** A Nipa release tag; the timestamp is the tag's {@code created_at} (0 when the server sent none). */
public class NipaTagSCMHead extends SCMHead implements TagSCMHead {
    @Serial
    private static final long serialVersionUID = 1L;

    private final long timestamp;

    public NipaTagSCMHead(@NonNull String name, long timestamp) {
        super(name);
        this.timestamp = timestamp;
    }

    @Override
    public long getTimestamp() {
        return timestamp;
    }

    @Override
    public String getPronoun() {
        return "Tag";
    }
}
