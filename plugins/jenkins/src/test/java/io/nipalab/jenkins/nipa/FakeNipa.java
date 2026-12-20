package io.nipalab.jenkins.nipa;

import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;

/** In-process stand-in for the Nipa REST API. Routes are "METHOD /path[?query]". */
final class FakeNipa implements AutoCloseable {
    record Reply(int status, String body) {}

    record Request(String method, String target, String authorization, String body) {}

    private final HttpServer server;
    private final Map<String, Reply> routes = new ConcurrentHashMap<>();
    /** Route + body substring → reply; checked before {@link #routes}. */
    private final Map<String, Reply> bodyRoutes = new ConcurrentHashMap<>();
    final List<Request> requests = new CopyOnWriteArrayList<>();

    FakeNipa() throws IOException {
        server = HttpServer.create(new InetSocketAddress(InetAddress.getLoopbackAddress(), 0), 0);
        server.createContext("/", exchange -> {
            String target = exchange.getRequestURI().getRawPath();
            if (exchange.getRequestURI().getRawQuery() != null) {
                target += "?" + exchange.getRequestURI().getRawQuery();
            }
            String body = new String(exchange.getRequestBody().readAllBytes(), StandardCharsets.UTF_8);
            requests.add(new Request(
                    exchange.getRequestMethod(), target, exchange.getRequestHeaders().getFirst("Authorization"), body));
            String route = exchange.getRequestMethod() + " " + target;
            Reply reply = null;
            for (Map.Entry<String, Reply> e : bodyRoutes.entrySet()) {
                int sep = e.getKey().indexOf('|');
                if (e.getKey().substring(0, sep).equals(route) && body.contains(e.getKey().substring(sep + 1))) {
                    reply = e.getValue();
                }
            }
            if (reply == null) {
                reply = routes.getOrDefault(route, new Reply(404, "{\"error\":\"not found\"}"));
            }
            byte[] bytes = reply.body().getBytes(StandardCharsets.UTF_8);
            exchange.getResponseHeaders().add("Content-Type", "application/json");
            exchange.sendResponseHeaders(reply.status(), bytes.length == 0 ? -1 : bytes.length);
            try (OutputStream out = exchange.getResponseBody()) {
                out.write(bytes);
            }
        });
        server.start();
    }

    FakeNipa on(String route, int status, String body) {
        routes.put(route, new Reply(status, body));
        return this;
    }

    /** Like {@link #on}, but only for requests whose body contains {@code bodyPart}. */
    FakeNipa onBody(String route, String bodyPart, int status, String body) {
        bodyRoutes.put(route + "|" + bodyPart, new Reply(status, body));
        return this;
    }

    String url() {
        return "http://127.0.0.1:" + server.getAddress().getPort();
    }

    @Override
    public void close() {
        server.stop(0);
    }
}
