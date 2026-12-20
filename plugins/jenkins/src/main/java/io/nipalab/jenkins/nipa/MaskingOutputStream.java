package io.nipalab.jenkins.nipa;

import hudson.console.LineTransformationOutputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayDeque;
import java.util.ArrayList;
import java.util.Deque;
import java.util.List;

/**
 * Copies the {@code nipa} CLI output to the build log line by line, replacing
 * every occurrence of the secrets with {@code ****}, and keeps the last lines
 * (already masked) so a failure can be explained.
 */
final class MaskingOutputStream extends LineTransformationOutputStream.Delegating {
    static final String MASK = "****";
    private static final int TAIL = 40;

    private final List<String> secrets = new ArrayList<>();
    private final Deque<String> tail = new ArrayDeque<>();

    MaskingOutputStream(OutputStream out, String... secrets) {
        super(out);
        for (String s : secrets) {
            if (s != null && !s.isEmpty()) {
                this.secrets.add(s);
            }
        }
    }

    @Override
    protected void eol(byte[] b, int len) throws IOException {
        String line = mask(new String(b, 0, len, StandardCharsets.UTF_8));
        out.write(line.getBytes(StandardCharsets.UTF_8));
        String trimmed = line.strip();
        if (!trimmed.isEmpty()) {
            synchronized (tail) {
                if (tail.size() == TAIL) {
                    tail.removeFirst();
                }
                tail.addLast(trimmed);
            }
        }
    }

    String mask(String line) {
        String result = line;
        for (String s : secrets) {
            result = result.replace(s, MASK);
        }
        return result;
    }

    /** The last non-empty lines written so far, oldest first. */
    List<String> tail() {
        synchronized (tail) {
            return new ArrayList<>(tail);
        }
    }

    /** The last non-empty line, or null. */
    String lastLine() {
        synchronized (tail) {
            return tail.peekLast();
        }
    }
}
