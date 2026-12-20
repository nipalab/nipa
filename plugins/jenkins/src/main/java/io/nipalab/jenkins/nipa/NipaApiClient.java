package io.nipalab.jenkins.nipa;

import com.fasterxml.jackson.core.JsonProcessingException;
import com.fasterxml.jackson.databind.DeserializationFeature;
import com.fasterxml.jackson.databind.JsonNode;
import com.fasterxml.jackson.databind.ObjectMapper;
import com.fasterxml.jackson.databind.json.JsonMapper;
import edu.umd.cs.findbugs.annotations.CheckForNull;
import java.io.IOException;
import java.net.URI;
import java.net.URLEncoder;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.SecureRandom;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import javax.net.ssl.SSLContext;
import javax.net.ssl.TrustManager;
import io.nipalab.jenkins.nipa.NipaModels.Branch;
import io.nipalab.jenkins.nipa.NipaModels.Check;
import io.nipalab.jenkins.nipa.NipaModels.CheckRequest;
import io.nipalab.jenkins.nipa.NipaModels.Commit;
import io.nipalab.jenkins.nipa.NipaModels.MergeRequest;
import io.nipalab.jenkins.nipa.NipaModels.MergeRequestList;
import io.nipalab.jenkins.nipa.NipaModels.Project;
import io.nipalab.jenkins.nipa.NipaModels.Tag;
import io.nipalab.jenkins.nipa.NipaModels.Tree;
import io.nipalab.jenkins.nipa.NipaModels.Version;

/**
 * Minimal Nipa REST client over {@link HttpClient}. Sends the project service
 * token as {@code Authorization: Bearer}; the token never appears in messages.
 */
public class NipaApiClient {
    static final ObjectMapper MAPPER = JsonMapper.builder()
            .disable(DeserializationFeature.FAIL_ON_UNKNOWN_PROPERTIES)
            .build();
    private static final Duration TIMEOUT = Duration.ofSeconds(30);
    static final int MR_PAGE_SIZE = 100;

    private final String baseUrl;
    @CheckForNull
    private final String token;
    private final HttpClient http;

    public NipaApiClient(String baseUrl, @CheckForNull String token, boolean skipTlsVerify) {
        this.baseUrl = stripTrailingSlash(baseUrl);
        this.token = token;
        this.http = sharedClient(skipTlsVerify);
    }

    // HttpClient owns a selector thread and a connection pool, so every
    // NipaApiClient shares one of two process-wide clients instead of building
    // (and leaking) one per webhook dispatch or step. Settings carry no
    // per-server state; the token travels per request.
    private static final HttpClient DEFAULT_HTTP = newHttpClient(false);

    /** Built on first use only, so the trust-all context exists only when a server opts in. */
    private static final class TrustAllHttp {
        static final HttpClient CLIENT = newHttpClient(true);
    }

    static HttpClient sharedClient(boolean skipTlsVerify) {
        return skipTlsVerify ? TrustAllHttp.CLIENT : DEFAULT_HTTP;
    }

    private static HttpClient newHttpClient(boolean skipTlsVerify) {
        HttpClient.Builder builder = HttpClient.newBuilder()
                .connectTimeout(Duration.ofSeconds(10))
                .followRedirects(HttpClient.Redirect.NEVER);
        if (skipTlsVerify) {
            builder.sslContext(trustAllContext());
        }
        return builder.build();
    }

    HttpClient httpClient() {
        return http;
    }

    public String getBaseUrl() {
        return baseUrl;
    }

    public Version getVersion() throws IOException, InterruptedException {
        return get("/version", Version.class);
    }

    public Project getProject(String org, String project) throws IOException, InterruptedException {
        return get(projectPath(org, project), Project.class);
    }

    public List<Branch> getBranches(String org, String project) throws IOException, InterruptedException {
        return Arrays.asList(get(projectPath(org, project) + "/branches", Branch[].class));
    }

    public List<Tag> getTags(String org, String project) throws IOException, InterruptedException {
        return Arrays.asList(get(projectPath(org, project) + "/tags", Tag[].class));
    }

    public Tag getTag(String org, String project, String name) throws IOException, InterruptedException {
        return get(projectPath(org, project) + "/tags/" + encode(name), Tag.class);
    }

    public MergeRequest getMergeRequest(String org, String project, long number)
            throws IOException, InterruptedException {
        return get(projectPath(org, project) + "/merge-requests/" + number, MergeRequest.class);
    }

    public List<Commit> getCommits(String org, String project, String branch, int limit)
            throws IOException, InterruptedException {
        String path = projectPath(org, project) + "/commits?branch=" + encode(branch) + "&limit=" + limit;
        return Arrays.asList(get(path, Commit[].class));
    }

    /**
     * {@code GET .../commits?branch=&start=&limit=}: the history of {@code branch}
     * (the default branch when null) starting at commit {@code start}, newest first.
     */
    public List<Commit> getCommitLog(String org, String project, @CheckForNull String branch, String start, int limit)
            throws IOException, InterruptedException {
        StringBuilder path = new StringBuilder(projectPath(org, project)).append("/commits?");
        if (branch != null && !branch.isEmpty()) {
            path.append("branch=").append(encode(branch)).append('&');
        }
        path.append("start=").append(encode(start)).append("&limit=").append(limit);
        return Arrays.asList(get(path.toString(), Commit[].class));
    }

    /**
     * The latest commit on {@code branch}, via {@code GET .../commits?branch=&limit=1}
     * (one call; the branch list has no by-name lookup). Throws a 404
     * {@link NipaApiException} when the branch does not exist or has no commits.
     */
    public String getBranchHead(String org, String project, String branch) throws IOException, InterruptedException {
        List<Commit> commits = getCommits(org, project, branch, 1);
        if (commits.isEmpty() || commits.get(0).id() == null || commits.get(0).id().isBlank()) {
            throw new NipaApiException("GET", projectPath(org, project) + "/commits", 404, "branch has no commits");
        }
        return commits.get(0).id();
    }

    /** One page of {@code GET .../merge-requests?status=&after=&limit=}. */
    public MergeRequestList getMergeRequests(String org, String project, String status, String after, int limit)
            throws IOException, InterruptedException {
        StringBuilder path = new StringBuilder(projectPath(org, project)).append("/merge-requests?limit=").append(limit);
        if (status != null && !status.isEmpty()) {
            path.append("&status=").append(encode(status));
        }
        if (after != null && !after.isEmpty()) {
            path.append("&after=").append(encode(after));
        }
        return get(path.toString(), MergeRequestList.class);
    }

    /** Every open merge request, following {@code next_cursor} page by page. */
    public List<MergeRequest> getOpenMergeRequests(String org, String project)
            throws IOException, InterruptedException {
        List<MergeRequest> all = new ArrayList<>();
        String after = null;
        // A cursor that does not advance would loop forever; MR numbers only grow.
        Set<String> seen = new HashSet<>();
        do {
            MergeRequestList page = getMergeRequests(org, project, "open", after, MR_PAGE_SIZE);
            if (page.mergeRequests() != null) {
                all.addAll(page.mergeRequests());
            }
            after = page.nextCursor();
        } while (after != null && !after.isEmpty() && seen.add(after));
        return all;
    }

    /**
     * One directory at a revision ({@code GET .../tree?rev=&path=}); {@code rev} is
     * a branch name or a commit id, {@code path} empty for the root. Needs the
     * {@code contents:read} scope.
     */
    public Tree getTree(String org, String project, String rev, String path) throws IOException, InterruptedException {
        return get(projectPath(org, project) + "/tree?" + revAndPath(rev, path), Tree.class);
    }

    /** The raw content of one file at a revision ({@code GET .../blob?rev=&path=}, {@code contents:read}). */
    public byte[] getBlob(String org, String project, String rev, String path) throws IOException, InterruptedException {
        String p = projectPath(org, project) + "/blob?" + revAndPath(rev, path);
        HttpRequest request = request(p).setHeader("Accept", "*/*").GET().build();
        HttpResponse<byte[]> response = http.send(request, HttpResponse.BodyHandlers.ofByteArray());
        if (response.statusCode() / 100 != 2) {
            throw new NipaApiException("GET", p.substring(0, p.indexOf('?')), response.statusCode(),
                    errorMessage(response.body()));
        }
        return response.body();
    }

    private static String revAndPath(String rev, String path) {
        StringBuilder q = new StringBuilder("rev=").append(encode(rev));
        if (path != null && !path.isEmpty()) {
            q.append("&path=").append(encode(path));
        }
        return q.toString();
    }

    public Check reportCheck(String org, String project, long number, CheckRequest check)
            throws IOException, InterruptedException {
        return reportCheck(org, project, number, check, TIMEOUT);
    }

    /** {@link #reportCheck(String, String, long, CheckRequest)} with its own request timeout. */
    public Check reportCheck(String org, String project, long number, CheckRequest check, Duration timeout)
            throws IOException, InterruptedException {
        String path = projectPath(org, project) + "/merge-requests/" + number + "/checks";
        byte[] body = MAPPER.writeValueAsBytes(check);
        HttpRequest request = request(path)
                .timeout(timeout)
                .header("Content-Type", "application/json")
                .POST(HttpRequest.BodyPublishers.ofByteArray(body))
                .build();
        return send("POST", path, request, Check.class);
    }

    private <T> T get(String path, Class<T> type) throws IOException, InterruptedException {
        return send("GET", path, request(path).GET().build(), type);
    }

    private HttpRequest.Builder request(String path) {
        HttpRequest.Builder b = HttpRequest.newBuilder(URI.create(baseUrl + path))
                .timeout(TIMEOUT)
                .setHeader("Accept", "application/json")
                .header("User-Agent", "nipa-jenkins-plugin");
        if (token != null && !token.isEmpty()) {
            b.header("Authorization", "Bearer " + token);
        }
        return b;
    }

    private <T> T send(String method, String path, HttpRequest request, Class<T> type)
            throws IOException, InterruptedException {
        HttpResponse<byte[]> response = http.send(request, HttpResponse.BodyHandlers.ofByteArray());
        String shownPath = path.contains("?") ? path.substring(0, path.indexOf('?')) : path;
        if (response.statusCode() / 100 != 2) {
            throw new NipaApiException(method, shownPath, response.statusCode(), errorMessage(response.body()));
        }
        try {
            return MAPPER.readValue(response.body(), type);
        } catch (JsonProcessingException e) {
            throw new IOException("Nipa " + method + " " + shownPath + " returned an unreadable response", e);
        }
    }

    static String errorMessage(byte[] body) {
        if (body == null || body.length == 0) {
            return null;
        }
        try {
            JsonNode node = MAPPER.readTree(body);
            if (node != null && node.hasNonNull("error")) {
                return node.get("error").asText();
            }
        } catch (IOException e) {
            // not JSON: fall through to the raw text
        }
        String text = new String(body, StandardCharsets.UTF_8).strip();
        return text.length() > 200 ? text.substring(0, 200) : text;
    }

    static String projectPath(String org, String project) {
        return "/api/v1/orgs/" + encode(org) + "/projects/" + encode(project);
    }

    static String encode(String segment) {
        return URLEncoder.encode(segment == null ? "" : segment, StandardCharsets.UTF_8).replace("+", "%20");
    }

    static String stripTrailingSlash(String url) {
        String u = url == null ? "" : url.strip();
        while (u.endsWith("/")) {
            u = u.substring(0, u.length() - 1);
        }
        return u;
    }

    private static SSLContext trustAllContext() {
        try {
            SSLContext ctx = SSLContext.getInstance("TLS");
            ctx.init(null, new TrustManager[] {new TrustAllManager()}, new SecureRandom());
            return ctx;
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException("cannot create a TLS context", e);
        }
    }
}
