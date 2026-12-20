package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import hudson.AbortException;

/**
 * URLs of the Nipa web UI (the SPA served on the server URL, routes from
 * {@code web/src/App.tsx}): the project {@code /{org}/{project}}, a branch
 * {@code .../tree/{branch}}, the tag list {@code .../tags}, a merge request
 * {@code .../merges/{number}} and a commit {@code .../commits/{id}}. Segments
 * are percent-encoded like the web UI's {@code encodeURIComponent}.
 */
final class NipaWebLinks {
    private NipaWebLinks() {}

    static String project(String serverUrl, String org, String project) {
        return NipaApiClient.stripTrailingSlash(serverUrl) + "/" + NipaApiClient.encode(org) + "/"
                + NipaApiClient.encode(project);
    }

    /** The web project URL of a configured binding, or null when none resolves. */
    @CheckForNull
    static String configured(@CheckForNull String serverId, String org, String project) {
        try {
            NipaBinding b = NipaGlobalConfiguration.get().resolveBinding("Nipa links", serverId, org, project);
            return project(b.server().getUrl(), org, project);
        } catch (AbortException e) {
            return null;
        }
    }

    static String branch(String projectUrl, String branch) {
        return projectUrl + "/tree/" + NipaApiClient.encode(branch);
    }

    static String tags(String projectUrl) {
        return projectUrl + "/tags";
    }

    static String mergeRequest(String projectUrl, long number) {
        return projectUrl + "/merges/" + number;
    }

    static String commit(String projectUrl, String commitId) {
        return projectUrl + "/commits/" + NipaApiClient.encode(commitId);
    }
}
