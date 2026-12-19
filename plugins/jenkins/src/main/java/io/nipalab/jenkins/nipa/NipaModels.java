package io.nipalab.jenkins.nipa;

import com.fasterxml.jackson.annotation.JsonIgnoreProperties;
import com.fasterxml.jackson.annotation.JsonInclude;
import com.fasterxml.jackson.annotation.JsonProperty;

/**
 * Typed views of the Nipa REST responses the plugin reads. Field names follow
 * {@code internal/http/model} in the Nipa repository; unknown fields are ignored
 * so newer servers stay compatible.
 */
public final class NipaModels {
    private NipaModels() {}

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
            @JsonProperty("commit_id") String commitId) {}

    /** One entry of {@code GET .../commits} ({@code CommitResponse}). */
    @JsonIgnoreProperties(ignoreUnknown = true)
    public record Commit(
            @JsonProperty("id") String id,
            @JsonProperty("message") String message,
            @JsonProperty("author_name") String authorName) {}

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
            @JsonProperty("target_branch") String targetBranch) {}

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
