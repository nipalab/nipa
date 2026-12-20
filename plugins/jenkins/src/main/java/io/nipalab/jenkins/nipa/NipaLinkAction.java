package io.nipalab.jenkins.nipa;

import hudson.model.Action;
import java.util.Objects;

/**
 * A sidebar link to a page of the Nipa web UI (project, branch, merge request
 * or commit). Persisted by Branch API on Multibranch jobs and folders, so it
 * only holds strings.
 */
public class NipaLinkAction implements Action {
    static final String ICON = "/plugin/nipa/images/nipa.svg";

    private final String displayName;
    private final String url;

    public NipaLinkAction(String displayName, String url) {
        this.displayName = displayName;
        this.url = url;
    }

    @Override
    public String getIconFileName() {
        return ICON;
    }

    @Override
    public String getDisplayName() {
        return displayName;
    }

    /** Absolute: Jenkins renders it as an external link. */
    @Override
    public String getUrlName() {
        return url;
    }

    public String getUrl() {
        return url;
    }

    @Override
    public boolean equals(Object o) {
        return o instanceof NipaLinkAction a && Objects.equals(displayName, a.displayName) && Objects.equals(url, a.url);
    }

    @Override
    public int hashCode() {
        return Objects.hash(displayName, url);
    }

    @Override
    public String toString() {
        return displayName + " " + url;
    }
}
