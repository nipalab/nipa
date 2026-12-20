package io.nipalab.jenkins.nipa;

import com.fasterxml.jackson.core.type.TypeReference;
import hudson.model.Run;
import hudson.scm.ChangeLogParser;
import hudson.scm.ChangeLogSet;
import hudson.scm.RepositoryBrowser;
import java.io.File;
import java.io.IOException;
import java.util.List;

/** Reads the JSON changelog {@link NipaChangeLog} wrote into the build directory. */
public class NipaChangeLogParser extends ChangeLogParser {
    @Override
    public ChangeLogSet<? extends ChangeLogSet.Entry> parse(Run build, RepositoryBrowser<?> browser, File changelogFile)
            throws IOException {
        List<NipaChangeLogSet.Record> records = List.of();
        if (changelogFile.isFile() && changelogFile.length() > 0) {
            records = NipaApiClient.MAPPER.readValue(changelogFile, new TypeReference<List<NipaChangeLogSet.Record>>() {});
        }
        return new NipaChangeLogSet(build, browser, records == null ? List.of() : records);
    }
}
