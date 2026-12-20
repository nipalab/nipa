package io.nipalab.jenkins.nipa;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.List;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

class NipaApiClientTest {
    private static final String P = "/api/v1/orgs/acme/projects/game";
    private FakeNipa nipa;
    private NipaApiClient client;

    @BeforeEach
    void setUp() throws IOException {
        nipa = new FakeNipa();
        client = new NipaApiClient(nipa.url() + "/", "nipa_st_secret", false);
    }

    @AfterEach
    void tearDown() {
        nipa.close();
    }

    @Test
    void clientsShareOneHttpClientPerTlsMode() {
        NipaApiClient a = new NipaApiClient("http://a.example", "nipa_st_a", false);
        NipaApiClient b = new NipaApiClient("http://b.example", "nipa_st_b", false);
        NipaApiClient insecure = new NipaApiClient("https://c.example", "nipa_st_c", true);
        NipaApiClient insecure2 = new NipaApiClient("https://d.example", null, true);
        assertTrue(a.httpClient() == b.httpClient(), "no HttpClient per call");
        assertTrue(insecure.httpClient() == insecure2.httpClient());
        assertFalse(a.httpClient() == insecure.httpClient(), "trust-all never leaks into verified TLS");
    }

    @Test
    void parsesVersionAndProject() throws Exception {
        nipa.on("GET /version", 200, "{\"version\":\"v1.2.3\",\"revision\":\"abc\",\"go_version\":\"go1.25\"}");
        nipa.on("GET " + P, 200, "{\"id\":\"p1\",\"org_id\":\"o1\",\"slug\":\"game\",\"name\":\"Game\",\"lock_scope\":\"global\"}");
        assertEquals("v1.2.3", client.getVersion().version());
        assertEquals("abc", client.getVersion().revision());
        NipaModels.Project p = client.getProject("acme", "game");
        assertEquals("p1", p.id());
        assertEquals("game", p.slug());
        assertEquals("Game", p.name());
        assertEquals("Bearer nipa_st_secret", nipa.requests.get(0).authorization());
        assertEquals(nipa.url(), client.getBaseUrl());
    }

    @Test
    void parsesBranchesTagsCommitsAndMergeRequests() throws Exception {
        nipa.on("GET " + P + "/branches", 200,
                "[{\"id\":\"b1\",\"name\":\"main\",\"is_default\":true,\"is_protected\":false,\"commit_id\":\"c9\",\"updated_at\":\"2026-01-01T00:00:00Z\"}]");
        nipa.on("GET " + P + "/tags", 200, "[{\"id\":\"t1\",\"name\":\"v1\",\"commit_id\":\"c2\",\"user_id\":\"u\"}]");
        nipa.on("GET " + P + "/tags/release%2F1", 200, "{\"id\":\"t2\",\"name\":\"release/1\",\"commit_id\":\"c3\"}");
        nipa.on("GET " + P + "/commits?branch=my%20fix&limit=1", 200,
                "[{\"id\":\"c7\",\"message\":\"fix\",\"author_name\":\"alice\",\"created_at\":\"2026-01-01T00:00:00Z\"}]");
        nipa.on("GET " + P + "/merge-requests/3", 200,
                "{\"id\":\"m1\",\"number\":3,\"title\":\"Fix\",\"status\":\"open\",\"source_branch\":\"fix\",\"target_branch\":\"main\",\"draft\":false}");

        List<NipaModels.Branch> branches = client.getBranches("acme", "game");
        assertEquals("c9", branches.get(0).commitId());
        assertTrue(branches.get(0).isDefault());
        assertEquals("main", branches.get(0).name());
        assertEquals("c2", client.getTags("acme", "game").get(0).commitId());
        assertEquals("c3", client.getTag("acme", "game", "release/1").commitId());
        assertEquals("alice", client.getCommits("acme", "game", "my fix", 1).get(0).authorName());
        assertEquals("c7", client.getBranchHead("acme", "game", "my fix"));
        NipaModels.MergeRequest mr = client.getMergeRequest("acme", "game", 3);
        assertEquals(3, mr.number());
        assertEquals("fix", mr.sourceBranch());
        assertEquals("main", mr.targetBranch());
        assertEquals("open", mr.status());
    }

    @Test
    void reportsCheckWithServerFieldNames() throws Exception {
        nipa.on("POST " + P + "/merge-requests/3/checks", 200,
                "{\"id\":\"k1\",\"name\":\"jenkins\",\"state\":\"success\",\"details_url\":\"http://ci/1\",\"reporter\":{}}");
        NipaModels.Check check = client.reportCheck(
                "acme", "game", 3, new NipaModels.CheckRequest("jenkins", "success", "http://ci/1", "c7"));
        assertEquals("k1", check.id());
        assertEquals("success", check.state());
        String body = nipa.requests.get(0).body();
        assertTrue(body.contains("\"head_commit_id\":\"c7\""), body);
        assertTrue(body.contains("\"details_url\":\"http://ci/1\""), body);
        assertTrue(body.contains("\"name\":\"jenkins\""), body);
    }

    @Test
    void mapsErrorStatuses() {
        nipa.on("GET " + P, 401, "{\"error\":\"invalid token\"}");
        NipaApiException e = assertThrows(NipaApiException.class, () -> client.getProject("acme", "game"));
        assertEquals(401, e.getStatus());
        assertTrue(e.getMessage().contains("rejected the service token"));
        assertTrue(e.getMessage().contains("invalid token"));
        assertFalse(e.getMessage().contains("nipa_st_secret"));

        nipa.on("GET " + P, 403, "forbidden");
        e = assertThrows(NipaApiException.class, () -> client.getProject("acme", "game"));
        assertTrue(e.getMessage().contains("not allowed"));
        assertTrue(e.getMessage().contains("forbidden"));

        e = assertThrows(NipaApiException.class, () -> client.getTag("acme", "game", "nope"));
        assertTrue(e.isNotFound());

        nipa.on("POST " + P + "/merge-requests/3/checks", 409, "{\"error\":\"the source branch moved since this check started\"}");
        e = assertThrows(NipaApiException.class, () -> client.reportCheck(
                "acme", "game", 3, new NipaModels.CheckRequest("j", "success", null, "c1")));
        assertTrue(e.isConflict());

        nipa.on("GET " + P, 500, "");
        e = assertThrows(NipaApiException.class, () -> client.getProject("acme", "game"));
        assertTrue(e.getMessage().contains("unexpected response"));
        nipa.on("GET " + P, 400, "{}");
        e = assertThrows(NipaApiException.class, () -> client.getProject("acme", "game"));
        assertTrue(e.getMessage().contains("rejected"));
    }

    @Test
    void emptyCommitListIsNotFound() {
        nipa.on("GET " + P + "/commits?branch=empty&limit=1", 200, "[]");
        NipaApiException e = assertThrows(NipaApiException.class, () -> client.getBranchHead("acme", "game", "empty"));
        assertTrue(e.isNotFound());
    }

    @Test
    void unreadableBodyIsAnIOException() {
        nipa.on("GET /version", 200, "<html>");
        IOException e = assertThrows(IOException.class, () -> client.getVersion());
        assertTrue(e.getMessage().contains("unreadable"));
    }

    @Test
    void noTokenSendsNoAuthorization() throws Exception {
        nipa.on("GET /version", 200, "{\"version\":\"v1\"}");
        new NipaApiClient(nipa.url(), null, true).getVersion();
        assertNull(nipa.requests.get(0).authorization());
    }

    @Test
    void helpers() {
        assertNull(NipaApiClient.errorMessage(new byte[0]));
        assertNull(NipaApiClient.errorMessage(null));
        assertEquals("x".repeat(200), NipaApiClient.errorMessage("x".repeat(300).getBytes(StandardCharsets.UTF_8)));
        assertEquals("", NipaApiClient.stripTrailingSlash(null));
        assertEquals("a%20b", NipaApiClient.encode("a b"));
        assertEquals("", NipaApiClient.encode(null));
    }

    @Test
    void listsOpenMergeRequestsAcrossPages() throws Exception {
        nipa.on("GET " + P + "/merge-requests?limit=100&status=open", 200,
                "{\"merge_requests\":[{\"number\":5,\"status\":\"open\",\"source_branch\":\"a\","
                        + "\"target_branch\":\"main\",\"draft\":true}],\"next_cursor\":\"5\"}");
        nipa.on("GET " + P + "/merge-requests?limit=100&status=open&after=5", 200,
                "{\"merge_requests\":[{\"number\":2,\"status\":\"open\",\"source_branch\":\"b\","
                        + "\"target_branch\":\"main\"}]}");
        List<NipaModels.MergeRequest> all = client.getOpenMergeRequests("acme", "game");
        assertEquals(2, all.size());
        assertTrue(all.get(0).draft());
        assertTrue(all.get(0).isOpen());
        assertEquals("b", all.get(1).sourceBranch());
    }

    @Test
    void mergeRequestPagingStopsOnARepeatedCursor() throws Exception {
        nipa.on("GET " + P + "/merge-requests?limit=100&status=open", 200,
                "{\"merge_requests\":null,\"next_cursor\":\"7\"}");
        nipa.on("GET " + P + "/merge-requests?limit=100&status=open&after=7", 200,
                "{\"merge_requests\":[],\"next_cursor\":\"7\"}");
        assertTrue(client.getOpenMergeRequests("acme", "game").isEmpty());
        assertEquals(2, nipa.requests.size());
    }

    @Test
    void readsTreesAndBlobsAtARevision() throws Exception {
        nipa.on("GET " + P + "/tree?rev=c1", 200,
                "{\"path\":\"\",\"entries\":[{\"name\":\"Jenkinsfile\",\"path\":\"Jenkinsfile\",\"type\":\"file\"}]}");
        nipa.on("GET " + P + "/tree?rev=c1&path=a%20b", 200, "{\"path\":\"a b\",\"entries\":[]}");
        nipa.on("GET " + P + "/blob?rev=c1&path=Jenkinsfile", 200, "node {}");
        assertEquals("Jenkinsfile", client.getTree("acme", "game", "c1", "").entries().get(0).name());
        assertTrue(client.getTree("acme", "game", "c1", "a b").entries().isEmpty());
        assertEquals("node {}", new String(client.getBlob("acme", "game", "c1", "Jenkinsfile"), StandardCharsets.UTF_8));
        NipaApiException e = assertThrows(NipaApiException.class, () -> client.getBlob("acme", "game", "c1", "nope"));
        assertTrue(e.isNotFound());
        assertFalse(e.getMessage().contains("rev="), e.getMessage());
    }

    @Test
    void tagTimestampsParseRfc3339() {
        assertEquals(1762603200000L, new NipaModels.Tag("t", "v1", "c1", "2025-11-08T12:00:00Z").createdAtMillis());
        assertEquals(1762603200123L,
                new NipaModels.Tag("t", "v1", "c1", "2025-11-08T12:00:00.123456789Z").createdAtMillis());
        assertEquals(0L, new NipaModels.Tag("t", "v1", "c1", null).createdAtMillis());
        assertEquals(0L, new NipaModels.Tag("t", "v1", "c1", "yesterday").createdAtMillis());
    }
}
