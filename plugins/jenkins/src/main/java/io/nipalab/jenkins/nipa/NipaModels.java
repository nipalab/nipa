package io.nipalab.jenkins.nipa;

import com.fasterxml.jackson.annotation.JsonIgnoreProperties;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonProperty;
import java.time.OffsetDateTime;
import java.time.format.DateTimeParseException;
import java.util.List;

/**
 * Typed views of the Nipa REST responses the plugin reads. Field names follow
 * {@code internal/http/model} in the Nipa repository; unknown fields are ignored
 * so newer servers stay compatible.
 */
public final class NipaModels {
    private NipaModels() {}

    /** An RFC 3339 timestamp (Go {@code time.Time}) in epoch milliseconds; 0 when blank or unreadable. */
    static long epochMillis(String timestamp) {
        if (timestamp == null || timestamp.isBlank()) {
            return 0L;
        }
        try {
            return OffsetDateTime.parse(timestamp).toInstant().toEpochMilli();
        } catch (DateTimeParseException e) {
            return 0L;
        }
    }

    /** {@code GET /version}. */
    @JsonIgnoreProperties(ignoreUnknown = true)
    public record Version(
            @JsonProperty("version") String version,
            @JsonProperty("revision") String revision) {}

    /** {@code GET /api/v1/orgs/{org}/projects/{project}} ({@code ProjectResponse}). */
    @JsonIgnoreProperties(ignoreUnknown = true)
    public record Project(
            @JsonProperty("id") String id,
            @JsonProperty("slug") String slug,
            @JsonProperty("name") String name) {}

    /** One entry of {@code GET .../branches} ({@code BranchResponse}). */
    @JsonIgnoreProperties(ignoreUnknown = true)
    public record Branch(
            @JsonProperty("id") String id,
            @JsonProperty("name") String name,
            @JsonProperty("is_default") boolean isDefault,
            @JsonProperty("commit_id") String commitId) {}

    /** {@code GET .../tags} entries and {@code GET .../tags/{name}} ({@code TagResponse}). */
    @JsonIgnoreProperties(ignoreUnknown = true)
    public record Tag(
            @JsonProperty("id") String id,
            @JsonProperty("name") String name,
            @JsonProperty("commit_id") String commitId,
            @JsonProperty("created_at") String createdAt) {

        /** {@code created_at} in epoch milliseconds, 0 when absent or unreadable. */
        public long createdAtMillis() {
            return epochMillis(createdAt);
        }
    }

    /** One entry of {@code GET .../commits} ({@code CommitResponse}). */
    @JsonIgnoreProperties(ignoreUnknown = true)
    public record Commit(
            @JsonProperty("id") String id,
            @JsonProperty("message") String message,
            @JsonProperty("author_name") String authorName,
            @JsonProperty("author_email") String authorEmail,
            @JsonProperty("created_at") String createdAt) {

        /** {@code created_at} in epoch milliseconds, 0 when absent or unreadable. */
        public long createdAtMillis() {
            return epochMillis(createdAt);
        }
    }

    /**
     * {@code GET .../merge-requests/{number}} ({@code MergeRequestResponse}). It
     * carries no head commit: the head is the source branch's latest commit.
     */
    @JsonIgnoreProperties(ignoreUnknown = true)
    public record MergeRequest(
            @JsonProperty("id") String id,
            @JsonProperty("number") long number,
            @JsonProperty("title") String title,
            @JsonProperty("status") String status,
            @JsonProperty("source_branch") String sourceBranch,
            @JsonProperty("target_branch") String targetBranch,
            @JsonProperty("draft") boolean draft) {

        boolean isOpen() {
            return "open".equals(status);
        }
    }

    /** {@code GET .../merge-requests} ({@code MergeRequestListResponse}). */
    @JsonIgnoreProperties(ignoreUnknown = true)
    public record MergeRequestList(
            @JsonProperty("merge_requests") List<MergeRequest> mergeRequests,
            @JsonProperty("next_cursor") String nextCursor) {}

    /** One entry of {@code GET .../tree} ({@code TreeEntryResponse}). */
    @JsonIgnoreProperties(ignoreUnknown = true)
    public record TreeEntry(
            @JsonProperty("name") String name,
            @JsonProperty("path") String path,
            @JsonProperty("type") String type,
            @JsonProperty("size_bytes") long sizeBytes) {}

    /** {@code GET .../tree?rev=&path=} ({@code TreeResponse}): one directory. */
    @JsonIgnoreProperties(ignoreUnknown = true)
    public record Tree(
            @JsonProperty("path") String path,
            @JsonProperty("entries") List<TreeEntry> entries) {}

    /** Body of {@code POST .../merge-requests/{number}/checks}. */
    @JsonInclude(JsonInclude.Include.NON_NULL)
    public record CheckRequest(
            @JsonProperty("name") String name,
            @JsonProperty("state") String state,
            @JsonProperty("details_url") String detailsUrl,
            @JsonProperty("head_commit_id") String headCommitId) {}

    /** Response of a check report ({@code MergeRequestCheckResponse}). */
    @JsonIgnoreProperties(ignoreUnknown = true)
    public record Check(
            @JsonProperty("id") String id,
            @JsonProperty("name") String name,
            @JsonProperty("state") String state,
            @JsonProperty("details_url") String detailsUrl) {}
}
