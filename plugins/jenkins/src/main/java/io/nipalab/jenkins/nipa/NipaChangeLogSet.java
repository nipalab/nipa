package io.nipalab.jenkins.nipa;

import com.fasterxml.jackson.annotation.JsonIgnoreProperties;
import com.fasterxml.jackson.annotation.JsonProperty;
import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.model.Run;
import hudson.model.User;
import hudson.scm.ChangeLogSet;
import hudson.scm.RepositoryBrowser;
import java.util.Collection;
import java.util.Iterator;
import java.util.List;

/** The Nipa commits a build brought in since the previous build of its job (newest first). */
public class NipaChangeLogSet extends ChangeLogSet<NipaChangeLogSet.Entry> {
    private final List<Entry> entries;

    NipaChangeLogSet(Run<?, ?> run, @CheckForNull RepositoryBrowser<?> browser, List<Record> records) {
        super(run, browser);
        this.entries = records.stream().map(r -> new Entry(this, r)).toList();
    }

    @Override
    public boolean isEmptySet() {
        return entries.isEmpty();
    }

    @NonNull
    @Override
    public Iterator<Entry> iterator() {
        return entries.iterator();
    }

    public List<Entry> getLogs() {
        return entries;
    }

    @Override
    public String getKind() {
        return "nipa";
    }

    /** One commit as stored in the changelog file ({@link NipaChangeLog}). */
    @JsonIgnoreProperties(ignoreUnknown = true)
    record Record(
            @JsonProperty("id") String id,
            @JsonProperty("message") String message,
            @JsonProperty("author") String author,
            @JsonProperty("author_email") String authorEmail,
            @JsonProperty("timestamp") long timestamp) {}

    /** One Nipa commit. The REST commit log carries no file list, so there are no affected paths. */
    public static class Entry extends ChangeLogSet.Entry {
        private final Record record;

        Entry(NipaChangeLogSet parent, Record record) {
            this.record = record;
            setParent(parent);
        }

        @Override
        public String getCommitId() {
            return record.id();
        }

        @Override
        public long getTimestamp() {
            return record.timestamp() > 0 ? record.timestamp() : -1;
        }

        @Override
        public String getMsg() {
            return record.message() == null ? "" : record.message().strip();
        }

        /** The Nipa author name as recorded on the commit. */
        public String getAuthorName() {
            return record.author() == null || record.author().isBlank() ? "unknown" : record.author();
        }

        public String getAuthorEmail() {
            return record.authorEmail();
        }

        /** The Jenkins user with the Nipa author's name as id, if there is one (never created). */
        @Override
        public User getAuthor() {
            String name = record.author();
            User u = name == null || name.isBlank() ? null : User.getById(name, false);
            return u == null ? User.getUnknown() : u;
        }

        @Override
        public Collection<String> getAffectedPaths() {
            return List.of();
        }
    }
}
