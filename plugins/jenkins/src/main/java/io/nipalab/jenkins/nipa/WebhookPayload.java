package io.nipalab.jenkins.nipa;

import com.fasterxml.jackson.databind.JsonNode;
import java.io.IOException;

/**
 * The parts of a Nipa webhook payload the plugin uses. Refs and commit ids from
 * the payload only select jobs; the revision to build is resolved again through
 * the REST API.
 */
record WebhookPayload(
        String event,
        String org,
        String project,
        String actor,
        String branch,
        boolean branchDeleted,
        String tag,
        long mrNumber,
        String mrSource,
        String mrTarget) {

    enum Kind {
        BRANCH,
        TAG,
        MERGE_REQUEST,
        NONE
    }

    static WebhookPayload parse(byte[] body) throws IOException {
        JsonNode root = NipaApiClient.MAPPER.readTree(body);
        if (root == null || !root.isObject()) {
            throw new IOException("payload is not a JSON object");
        }
        JsonNode change = root.path("changes").path(0);
        JsonNode mr = root.path("merge_request");
        return new WebhookPayload(
                text(root.path("event")),
                text(root.path("organization").path("slug")),
                text(root.path("project").path("slug")),
                text(root.path("actor").path("username")),
                text(change.path("branch")),
                change.path("deleted").asBoolean(false),
                text(root.path("tag").path("name")),
                mr.path("number").asLong(0),
                text(mr.path("source_branch")),
                text(mr.path("target_branch")));
    }

    private static String text(JsonNode node) {
        return node.isValueNode() ? node.asText("") : "";
    }

    Kind kind() {
        if (event.equals("push")) {
            return branch.isEmpty() || branchDeleted ? Kind.NONE : Kind.BRANCH;
        }
        if (event.startsWith("tag.")) {
            return tag.isEmpty() ? Kind.NONE : Kind.TAG;
        }
        if (event.startsWith("mr.")) {
            return mrNumber > 0 ? Kind.MERGE_REQUEST : Kind.NONE;
        }
        return Kind.NONE;
    }

    /** A short human label for the ref, e.g. {@code main}, {@code tag v1}, {@code MR !3}. */
    String refLabel() {
        return switch (kind()) {
            case BRANCH -> branch;
            case TAG -> "tag " + tag;
            case MERGE_REQUEST -> "MR !" + mrNumber;
            case NONE -> "";
        };
    }
}
