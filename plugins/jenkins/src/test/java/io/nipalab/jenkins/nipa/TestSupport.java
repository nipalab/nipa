package io.nipalab.jenkins.nipa;

import com.cloudbees.plugins.credentials.CredentialsScope;
import com.cloudbees.plugins.credentials.SystemCredentialsProvider;
import hudson.util.Secret;
import java.io.IOException;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.util.List;
import org.jenkinsci.plugins.plaincredentials.impl.StringCredentialsImpl;
import org.jvnet.hudson.test.JenkinsRule;

final class TestSupport {
    static final String SECRET = "s3cret";
    static final String TOKEN = "nipa_st_token";

    private TestSupport() {}

    static void addSecret(String id, String value) throws IOException {
        SystemCredentialsProvider.getInstance().getCredentials()
                .add(new StringCredentialsImpl(CredentialsScope.GLOBAL, id, "", Secret.fromString(value)));
        SystemCredentialsProvider.getInstance().save();
    }

    /** A project binding with the given token and webhook secret credential ids. */
    static NipaProject project(String org, String project, String tokenId, String hookId) {
        NipaProject p = new NipaProject(org, project);
        p.setCredentialsId(tokenId);
        p.setWebhookSecretCredentialsId(hookId);
        return p;
    }

    /** Registers server "nipa" at {@code url} with project acme/game (token "tok", webhook secret "hook"). */
    static NipaServer configureServer(String url) throws IOException {
        addSecret("tok", TOKEN);
        addSecret("hook", SECRET);
        NipaServer s = new NipaServer("nipa", url);
        s.setProjects(List.of(project("acme", "game", "tok", "hook")));
        NipaGlobalConfiguration.get().setServers(List.of(s));
        return s;
    }

    record Reply(int status, String body) {}

    static Reply post(JenkinsRule j, String query, byte[] body, String signature, String delivery) throws Exception {
        HttpRequest.Builder b = HttpRequest.newBuilder(URI.create(j.getURL() + "nipa-webhook/" + query))
                .header("Content-Type", "application/json")
                .POST(HttpRequest.BodyPublishers.ofByteArray(body));
        if (signature != null) {
            b.header("X-Nipa-Signature", signature);
        }
        if (delivery != null) {
            b.header("X-Nipa-Delivery", delivery);
        }
        return send(b.build());
    }

    /** Sends the body chunked (no Content-Length), so the size cap on the read is what rejects it. */
    static Reply postChunked(JenkinsRule j, byte[] body, String signature) throws Exception {
        return send(HttpRequest.newBuilder(URI.create(j.getURL() + "nipa-webhook/"))
                .header("X-Nipa-Signature", signature)
                .POST(HttpRequest.BodyPublishers.ofInputStream(() -> new java.io.ByteArrayInputStream(body)))
                .build());
    }

    static Reply get(JenkinsRule j) throws Exception {
        return send(HttpRequest.newBuilder(URI.create(j.getURL() + "nipa-webhook/")).GET().build());
    }

    private static Reply send(HttpRequest r) throws Exception {
        HttpResponse<String> rsp = HttpClient.newHttpClient().send(r, HttpResponse.BodyHandlers.ofString());
        return new Reply(rsp.statusCode(), rsp.body().strip());
    }

    static byte[] bytes(String s) {
        return s.getBytes(StandardCharsets.UTF_8);
    }

    static String envelope(String event, String extra) {
        return envelope("acme", "game", event, extra);
    }

    static String envelope(String org, String project, String event, String extra) {
        return "{\"event\":\"" + event + "\",\"actor\":{\"id\":\"u1\",\"username\":\"alice\"},"
                + "\"organization\":{\"slug\":\"" + org + "\"},\"project\":{\"slug\":\"" + project
                + "\",\"default_branch\":\"main\"},"
                + "\"webhook_id\":\"w1\"" + (extra.isEmpty() ? "" : "," + extra) + "}";
    }
}
