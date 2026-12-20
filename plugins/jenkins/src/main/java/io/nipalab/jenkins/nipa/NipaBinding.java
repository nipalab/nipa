package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.AbortException;
import hudson.util.Secret;

/** A configured {@link NipaProject} together with the {@link NipaServer} it lives under. */
final class NipaBinding {
    private final NipaServer server;
    private final NipaProject project;

    NipaBinding(NipaServer server, NipaProject project) {
        this.server = server;
        this.project = project;
    }

    NipaServer server() {
        return server;
    }

    NipaProject project() {
        return project;
    }

    String serverId() {
        return server.getId();
    }

    /** {@code serverId/org/project}: unique across the configuration. */
    String id() {
        return server.getId() + "/" + project.getSlug();
    }

    /** A REST client authenticated with this project's service token. */
    @NonNull
    NipaApiClient client() throws AbortException {
        Secret token = project.token();
        if (token == null) {
            throw new AbortException("Nipa project " + project.getSlug() + " on server '" + server.getId()
                    + "' has no service token credential (Secret text) configured or the credential '"
                    + project.getCredentialsId() + "' was not found");
        }
        return new NipaApiClient(server.getUrl(), token.getPlainText(), server.isSkipTlsVerify());
    }
}
