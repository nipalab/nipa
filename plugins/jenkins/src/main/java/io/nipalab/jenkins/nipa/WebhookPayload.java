package io.nipalab.jenkins.nipa;

import com.fasterxml.jackson.core.JsonParser;
import com.fasterxml.jackson.core.JsonToken;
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
        boolean branchCreated,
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

    /** The {@code organization.slug} / {@code project.slug} pair a delivery claims to be for. */
    record Target(String org, String project) {}

    /**
     * Reads only {@code organization.slug} and {@code project.slug} from a body
     * that is NOT yet authenticated, or null when either is missing or the body
     * is not a JSON object. The result is used for one thing only: choosing which
     * configured project's secret to verify the signature with. A forged value can
     * at most make the endpoint try another project's secret, which then fails to
     * verify; nothing else is read or acted on until a signature matches.
     *
     * <p>Streaming and shallow on purpose: other top-level members are skipped
     * without building a tree, and it stops as soon as both slugs are known.
     */
    static Target peekTarget(byte[] body) {
        String org = null;
        String project = null;
        try (JsonParser p = NipaApiClient.MAPPER.getFactory().createParser(body)) {
            if (p.nextToken() != JsonToken.START_OBJECT) {
                return null;
            }
            while ((org == null || project == null) && p.nextToken() == JsonToken.FIELD_NAME) {
                String name = p.currentName();
                JsonToken value = p.nextToken();
                if (value == JsonToken.START_OBJECT && "organization".equals(name) && org == null) {
                    org = slug(p);
                } else if (value == JsonToken.START_OBJECT && "project".equals(name) && project == null) {
                    project = slug(p);
                } else {
                    p.skipChildren();
                }
            }
        } catch (IOException e) {
            return null;
        }
        if (org == null || org.isEmpty() || project == null || project.isEmpty()) {
            return null;
        }
        return new Target(org, project);
    }

    /** The string {@code slug} member of the object the parser is in; consumes the object. */
    private static String slug(JsonParser p) throws IOException {
        String slug = null;
        while (p.nextToken() == JsonToken.FIELD_NAME) {
            String name = p.currentName();
            JsonToken value = p.nextToken();
            if ("slug".equals(name) && value == JsonToken.VALUE_STRING && slug == null) {
                slug = p.getText();
            } else {
                p.skipChildren();
            }
        }
        return slug;
    }

    static WebhookPayload parse(byte[] body) throws IOException {
        JsonNode root = NipaApiClient.MAPPER.readTree(body);
        if (root == null || !root.isObject()) {
            throw new IOException("payload is not a JSON object");
        }
        JsonNode change = root.path("changes").path(0);
        JsonNode mr = root.path("merge_request");
        String event = text(root.path("event"));
        // push: changes[0].branch; branch.created / branch.deleted: branch.name
        String branch = text(change.path("branch"));
        if (branch.isEmpty() && event.startsWith("branch.")) {
            branch = text(root.path("branch").path("name"));
        }
        return new WebhookPayload(
                event,
                text(root.path("organization").path("slug")),
                text(root.path("project").path("slug")),
                text(root.path("actor").path("username")),
                branch,
                change.path("created").asBoolean(false),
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
