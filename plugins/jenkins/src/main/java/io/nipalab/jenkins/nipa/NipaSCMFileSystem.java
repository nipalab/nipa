package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.Extension;
import hudson.model.Item;
import hudson.model.TaskListener;
import hudson.scm.SCM;
import hudson.scm.SCMDescriptor;
import java.io.ByteArrayInputStream;
import java.io.FileNotFoundException;
import java.io.IOException;
import java.io.InputStream;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import jenkins.scm.api.SCMFile;
import jenkins.scm.api.SCMFileSystem;
import jenkins.scm.api.SCMHead;
import jenkins.scm.api.SCMRevision;
import jenkins.scm.api.SCMSource;
import jenkins.scm.api.SCMSourceDescriptor;

/**
 * Read-only view of a Nipa project at one commit over the REST API: directory
 * listings from {@code GET .../tree?rev=&path=}, file content from
 * {@code GET .../blob?rev=&path=} (both need the {@code contents:read} scope).
 * Lets Multibranch probe for and read the Jenkinsfile without a checkout.
 */
public class NipaSCMFileSystem extends SCMFileSystem {
    private final NipaApiClient client;
    private final String org;
    private final String project;
    private final String commit;
    /** Directory path → entries, or null for a directory that does not exist. */
    private final Map<String, List<NipaModels.TreeEntry>> listings = new HashMap<>();

    NipaSCMFileSystem(NipaApiClient client, String org, String project, @NonNull NipaSCMRevision revision) {
        super(revision);
        this.client = client;
        this.org = org;
        this.project = project;
        this.commit = revision.getCommitId();
    }

    @Override
    public long lastModified() {
        return 0L;
    }

    @NonNull
    @Override
    public SCMFile getRoot() {
        return new NipaSCMFile(this);
    }

    /** The entries of a directory, or null when it does not exist at this commit. */
    @CheckForNull
    synchronized List<NipaModels.TreeEntry> list(String dir) throws IOException, InterruptedException {
        if (listings.containsKey(dir)) {
            return listings.get(dir);
        }
        List<NipaModels.TreeEntry> entries;
        try {
            NipaModels.Tree tree = client.getTree(org, project, commit, dir);
            entries = tree.entries() == null ? List.of() : tree.entries();
        } catch (NipaApiException e) {
            if (!e.isNotFound()) {
                throw e;
            }
            entries = null;
        }
        listings.put(dir, entries);
        return entries;
    }

    byte[] read(String path) throws IOException, InterruptedException {
        try {
            return client.getBlob(org, project, commit, path);
        } catch (NipaApiException e) {
            if (e.isNotFound()) {
                throw new FileNotFoundException(path + " does not exist at " + commit);
            }
            throw e;
        }
    }

    /** A file or directory below the root; its type comes from the parent's listing. */
    static final class NipaSCMFile extends SCMFile {
        private final NipaSCMFileSystem fs;

        NipaSCMFile(NipaSCMFileSystem fs) {
            this.fs = fs;
            type(Type.DIRECTORY);
        }

        private NipaSCMFile(NipaSCMFile parent, String name, @CheckForNull Type known) {
            super(parent, name);
            this.fs = parent.fs;
            if (known != null) {
                type(known);
            }
        }

        @NonNull
        @Override
        protected SCMFile newChild(@NonNull String name, boolean assumeIsDirectory) {
            return new NipaSCMFile(this, name, assumeIsDirectory ? Type.DIRECTORY : null);
        }

        @NonNull
        @Override
        public Iterable<SCMFile> children() throws IOException, InterruptedException {
            List<NipaModels.TreeEntry> entries = fs.list(isRoot() ? "" : getPath());
            List<SCMFile> out = new ArrayList<>();
            if (entries != null) {
                for (NipaModels.TreeEntry e : entries) {
                    out.add(new NipaSCMFile(this, e.name(), typeOf(e.type())));
                }
            }
            return out;
        }

        @Override
        public long lastModified() {
            return 0L;
        }

        @NonNull
        @Override
        protected Type type() throws IOException, InterruptedException {
            SCMFile parent = parent();
            List<NipaModels.TreeEntry> entries = fs.list(parent == null || parent.isRoot() ? "" : parent.getPath());
            if (entries != null) {
                for (NipaModels.TreeEntry e : entries) {
                    if (getName().equals(e.name())) {
                        return typeOf(e.type());
                    }
                }
            }
            return Type.NONEXISTENT;
        }

        static Type typeOf(@CheckForNull String type) {
            if ("tree".equals(type)) {
                return Type.DIRECTORY;
            }
            if ("file".equals(type)) {
                return Type.REGULAR_FILE;
            }
            return Type.OTHER;
        }

        @NonNull
        @Override
        public InputStream content() throws IOException, InterruptedException {
            return new ByteArrayInputStream(fs.read(getPath()));
        }
    }

    @Extension
    public static class BuilderImpl extends SCMFileSystem.Builder {
        @Override
        public boolean supports(SCM source) {
            return source instanceof NipaSCM;
        }

        @Override
        public boolean supports(SCMSource source) {
            return source instanceof NipaSCMSource;
        }

        @Override
        protected boolean supportsDescriptor(SCMDescriptor descriptor) {
            return descriptor instanceof NipaSCM.DescriptorImpl;
        }

        @Override
        protected boolean supportsDescriptor(SCMSourceDescriptor descriptor) {
            return descriptor instanceof NipaSCMSource.DescriptorImpl;
        }

        @Override
        public SCMFileSystem build(@NonNull Item owner, @NonNull SCM scm, @CheckForNull SCMRevision rev)
                throws IOException, InterruptedException {
            if (!(scm instanceof NipaSCM nipa)) {
                return null;
            }
            String commit = rev instanceof NipaSCMRevision r ? r.getCommitId() : nipa.resolveCommit();
            if (commit == null) {
                return null;
            }
            SCMRevision revision = rev instanceof NipaSCMRevision r ? r
                    : new NipaSCMRevision(nipa.head(), commit);
            return new NipaSCMFileSystem(nipa.binding().client(), nipa.getOrg(), nipa.getProject(),
                    (NipaSCMRevision) revision);
        }

        @Override
        public SCMFileSystem build(@NonNull SCMSource source, @NonNull SCMHead head, @CheckForNull SCMRevision rev)
                throws IOException, InterruptedException {
            if (!(source instanceof NipaSCMSource nipa)) {
                return null;
            }
            SCMRevision revision = rev instanceof NipaSCMRevision ? rev : nipa.fetch(head, TaskListener.NULL);
            if (!(revision instanceof NipaSCMRevision r)) {
                return null;
            }
            return new NipaSCMFileSystem(nipa.client(), nipa.getOrg(), nipa.getProject(), r);
        }
    }
}
