package io.nipalab.jenkins.nipa;

import java.io.IOException;

/** A non-2xx answer from the Nipa REST API. Never carries the token. */
public class NipaApiException extends IOException {
    private static final long serialVersionUID = 1L;

    private final int status;

    public NipaApiException(String method, String path, int status, String serverMessage) {
        super(describe(method, path, status, serverMessage));
        this.status = status;
    }

    public int getStatus() {
        return status;
    }

    public boolean isNotFound() {
        return status == 404;
    }

    public boolean isConflict() {
        return status == 409;
    }

    static String describe(String method, String path, int status, String serverMessage) {
        String what =
                switch (status) {
                    case 400 -> "the request was rejected";
                    case 401 -> "the server rejected the service token (unknown, revoked or expired)";
                    case 403 -> "the service token is not allowed to do this (missing scope or project access)";
                    case 404 -> "not found";
                    case 409 -> "conflict";
                    default -> "unexpected response";
                };
        StringBuilder sb = new StringBuilder("Nipa ")
                .append(method)
                .append(' ')
                .append(path)
                .append(" failed with HTTP ")
                .append(status)
                .append(": ")
                .append(what);
        if (serverMessage != null && !serverMessage.isBlank()) {
            sb.append(" (").append(serverMessage.strip()).append(')');
        }
        return sb.toString();
    }
}
