package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.Extension;
import hudson.model.Descriptor;
import hudson.scm.RepositoryBrowser;
import java.io.IOException;
import java.net.URI;
import java.net.URL;
import org.kohsuke.stapler.DataBoundConstructor;

/** Links changelog entries to the commit page of the Nipa web UI ({@code /{org}/{project}/commits/{id}}). */
public class NipaRepositoryBrowser extends RepositoryBrowser<NipaChangeLogSet.Entry> {
    private static final long serialVersionUID = 1L;

    private final String projectUrl;

    /** @param projectUrl the project page, {@code https://nipa.example.com/acme/game} */
    @DataBoundConstructor
    public NipaRepositoryBrowser(String projectUrl) {
        this.projectUrl = NipaApiClient.stripTrailingSlash(projectUrl);
    }

    public String getProjectUrl() {
        return projectUrl;
    }

    @Override
    public URL getChangeSetLink(NipaChangeLogSet.Entry changeSet) throws IOException {
        if (changeSet.getCommitId() == null || changeSet.getCommitId().isBlank()) {
            return null;
        }
        try {
            return URI.create(NipaWebLinks.commit(projectUrl, changeSet.getCommitId())).toURL();
        } catch (IllegalArgumentException e) {
            throw new IOException("invalid Nipa project URL " + projectUrl, e);
        }
    }

    @Extension
    public static class DescriptorImpl extends Descriptor<RepositoryBrowser<?>> {
        @NonNull
        @Override
        public String getDisplayName() {
            return "Nipa";
        }
    }
}
