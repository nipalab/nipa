package io.nipalab.jenkins.nipa;

import java.io.File;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;

/**
 * A shell script standing in for the {@code nipa} CLI. Every call appends
 * {@code pwd=}, {@code argv: ...} and {@code token=set|unset} to a log file and
 * prints the token (so masking can be checked). {@code clone} creates
 * {@code .nipa/config} (url, branch, sparse) and {@code marker.txt} in the
 * current directory; {@code switch} updates the config like the real CLI.
 * {@code FAKE_NIPA_FAIL=scope|revoked|missing} makes it fail.
 */
final class FakeCli {
    static final String SCRIPT = """
            #!/bin/sh
            LOG='@LOG@'
            {
              printf 'pwd=%s\\n' "$PWD"
              printf 'argv:'
              for a in "$@"; do printf ' %s' "$a"; done
              printf '\\n'
              if [ -n "$NIPA_SERVICE_TOKEN" ]; then echo token=set; else echo token=unset; fi
            } >> "$LOG"
            echo "fake nipa sees token $NIPA_SERVICE_TOKEN"
            case "$FAKE_NIPA_FAIL" in
              scope) echo 'Error: service token lacks the "contents:read" scope' >&2; exit 1;;
              revoked) echo 'Error: the server rejected NIPA_SERVICE_TOKEN: the token is unknown, revoked or expired' >&2; exit 1;;
              missing) echo 'Error: branch "nope" not found' >&2; exit 127;;
            esac
            cfg() {
              sparse=$(cat .nipa/sparse)
              s=''
              if [ -n "$sparse" ]; then s=",\\"sparse\\":[\\"$(echo "$sparse" | sed 's/,/","/g')\\"]"; fi
              printf '{"url":"%s","branch":"%s"%s%s}\\n' "$(cat .nipa/url)" "$(cat .nipa/branch)" "$s" "$1" > .nipa/config
            }
            cmd=$1; shift
            case "$cmd" in
              clone)
                branch=main; sparse=''; url=''
                while [ $# -gt 0 ]; do
                  case "$1" in
                    -b) branch=$2; shift 2;;
                    --sparse) sparse=$2; shift 2;;
                    *) if [ -z "$url" ]; then url=$1; fi; shift;;
                  esac
                done
                mkdir -p .nipa
                echo "$url" > .nipa/url; echo "$branch" > .nipa/branch; echo "$sparse" > .nipa/sparse
                cfg ''
                echo cloned > marker.txt
                echo "Cloned $url";;
              switch)
                [ "$1" = --force ] && shift
                case "$1" in
                  --tag) cfg ",\\"head\\":{\\"kind\\":\\"tag\\",\\"name\\":\\"$2\\"}";;
                  --commit) cfg ",\\"head\\":{\\"kind\\":\\"commit\\",\\"name\\":\\"$2\\"}";;
                  *) echo "$1" > .nipa/branch; cfg '';;
                esac;;
              update) echo 'Already up to date.';;
            esac
            exit 0
            """;

    final Path dir;
    final Path log;

    /** Writes {@code nipa} into a new directory under {@code parent}. */
    FakeCli(File parent) throws IOException {
        dir = Files.createDirectories(parent.toPath().resolve("fake-nipa-" + System.nanoTime()));
        log = dir.resolve("calls.log");
        Path bin = dir.resolve("nipa");
        Files.writeString(bin, script(log.toString()), StandardCharsets.UTF_8);
        if (!bin.toFile().setExecutable(true, false)) {
            throw new IOException("cannot chmod " + bin);
        }
    }

    static String script(String logPath) {
        return SCRIPT.replace("@LOG@", logPath);
    }

    /** The {@code argv:} lines logged so far, without the prefix. */
    List<String> calls() throws IOException {
        List<String> out = new ArrayList<>();
        if (!Files.exists(log)) {
            return out;
        }
        for (String line : Files.readAllLines(log, StandardCharsets.UTF_8)) {
            if (line.startsWith("argv: ")) {
                out.add(line.substring("argv: ".length()));
            }
        }
        return out;
    }

    String rawLog() throws IOException {
        return Files.exists(log) ? Files.readString(log, StandardCharsets.UTF_8) : "";
    }

    void reset() throws IOException {
        Files.deleteIfExists(log);
    }
}
