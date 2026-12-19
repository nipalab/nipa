# Jenkins plugin

The Nipa Jenkins plugin (`plugins/jenkins`, Apache 2.0) starts Jenkins jobs
from Nipa webhooks and reports merge request checks back to Nipa. It is
distributed as a private `.hpi` built from this repository; it is not on the
public Jenkins update center.

Phase 1 (this version) covers the webhook trigger, the `NIPA_*` build
variables and the `nipaReportCheck` step. Checkout still uses the `nipa` CLI
with a service token (see below). A Nipa SCM and a `nipa` CLI tool installer
come later.

## Requirements

| | Version |
| --- | --- |
| Jenkins | 2.580.3 (current LTS line) or newer |
| Java (Jenkins controller) | 21 |
| Plugins pulled in | Credentials, Plain Credentials, Jackson 2 API, Structs, Pipeline: Step API |

Built against parent POM `org.jenkins-ci.plugins:plugin`
6.2250.va_d01d559a_209 and the plugin BOM `io.jenkins.tools.bom:bom-2.580.x`
7583.vcc321db_c34c1.

## Build and install

```sh
make jenkins-build     # bin/nipa-jenkins.hpi (uses plugins/jenkins/mvnw, needs JDK 21)
make jenkins-test      # tests, SpotBugs and the 80% coverage gate
```

In Jenkins: **Manage Jenkins → Plugins → Advanced settings → Deploy Plugin**,
choose `bin/nipa-jenkins.hpi` and restart Jenkins.

## 1. Create a project service token in Nipa

As a project admin, **Settings → Service tokens** (or
`POST /api/v1/orgs/{org}/projects/{project}/service-tokens`) with:

| Scope | Used for |
| --- | --- |
| `read` | resolving the branch / tag / merge request head for each webhook |
| `checks:write` | `nipaReportCheck` |
| `contents:read` | `nipa clone` / `nipa update` in the job (`NIPA_SERVICE_TOKEN`) |

```json
{"name": "Jenkins", "scopes": ["read", "checks:write", "contents:read"]}
```

Copy the `nipa_st_...` value (it is shown once). A token belongs to one
project: use one token (and one Nipa server entry in Jenkins) per project, or
give each project its own server entry with the same URL.

## 2. Add credentials in Jenkins

**Manage Jenkins → Credentials → System → Global**, two *Secret text*
credentials:

- the service token, e.g. id `nipa-game-token`;
- the webhook signing secret (created in step 4), e.g. id `nipa-game-hook`.

## 3. Configure the Nipa server

**Manage Jenkins → System → Nipa → Add Nipa server**:

| Field | Meaning |
| --- | --- |
| ID | Short id used by jobs and `nipaReportCheck` (`nipa`, `nipa-prod`, ...) |
| Server URL | e.g. `https://nipa.example.com` |
| Service token | the Secret text credential from step 2 |
| Webhook secret | the Secret text credential holding the webhook secret |
| nipa CLI download URL template | optional; used by the phase-2 tool installer to download the `nipa` CLI. Placeholders `{version}`, `{os}` (`linux`, `darwin`, `windows`) and `{arch}` (`amd64`, `arm64`), e.g. `https://downloads.example.com/nipa/{version}/nipa_{os}_{arch}.tar.gz`. Must be an http(s) URL. Not used yet. |
| Skip TLS verification (advanced) | off by default; only for self-signed test servers |

**Test connection** calls `GET /version` and checks that the token credential
exists and looks like a service token. Only administrators can see or change
this page.

## 4. Create the webhook in Nipa

**Settings → Webhooks → Add**:

- URL: `https://<jenkins>/nipa-webhook/` (add `?server=<id>` to check the
  signature only against that server's secret; without it, every configured
  server's secret is tried);
- events: `push`, `tag.created`, `mr.created`, `mr.synchronized`,
  `mr.reopened` (plus any other event a job lists);
- copy the signing secret into the *Webhook secret* credential.

A Jenkins on a private network needs its host in the Nipa server's
`WEBHOOK_EGRESS_ALLOWLIST` (see [WEBHOOKS.md](WEBHOOKS.md)). **Send test**
delivers a `ping`, answered with `200 pong`.

### What the endpoint does

1. Accepts `POST` only (405 otherwise) and bodies up to 10 MiB (413).
2. Verifies `X-Nipa-Signature` (`sha256=` + hex HMAC-SHA256 of the raw body)
   in constant time before parsing; a missing or wrong signature is 401.
3. Answers `200 duplicate` for an `X-Nipa-Delivery` it has already seen, or
   for a signed body it has already seen under any delivery id (an in-memory
   LRU of 2048 entries, cleared when Jenkins restarts).
4. Finds the jobs whose Nipa trigger matches and answers `202` (or
   `200 no matching jobs`) right away.
5. In the background, resolves the revision through the REST API with the
   server's token: the branch's latest commit (`push`), the tag's commit
   (`tag.*`), or the merge request's source branch head (`mr.*`). The commit
   ids in the payload are never used. When the ref no longer exists (deleted
   branch or tag, unknown merge request), nothing is scheduled. If Nipa cannot
   be reached, the delivery id is forgotten so a redelivery from Nipa retries.

## 5. Opt jobs in

Freestyle: **Build Triggers → Build when Nipa sends a webhook**. Pipeline:

```groovy
properties([pipelineTriggers([
  nipa(server: 'nipa', org: 'acme', project: 'game',
       events: 'push, tag.created, mr.created, mr.synchronized, mr.reopened',
       branchRegex: 'main|release/.*')
])])
```

(declarative: `triggers { nipa(server: 'nipa', org: 'acme', project: 'game') }`).

- `server` — server id; empty matches any configured server.
- `events` — comma or space separated; default as above.
- `branchRegex` — optional, whole-string match against the pushed branch
  (`push`) or the merge request **target** branch (`mr.*`); tag events ignore it.

Each build gets a cause such as *Started by Nipa push on main by alice
(acme/game)* and these environment variables (empty when not applicable):

| Variable | Value |
| --- | --- |
| `NIPA_SERVER` | server id the webhook was verified against |
| `NIPA_EVENT` | `push`, `tag.created`, `mr.created`, ... |
| `NIPA_DELIVERY` | `X-Nipa-Delivery` |
| `NIPA_ORG`, `NIPA_PROJECT` | organization and project slugs |
| `NIPA_BRANCH` | pushed branch, or the MR source branch |
| `NIPA_TAG` | tag name |
| `NIPA_MR_NUMBER`, `NIPA_MR_SOURCE`, `NIPA_MR_TARGET` | merge request (from the REST API) |
| `NIPA_HEAD_COMMIT` | commit id resolved through the REST API |

Two webhooks for the same job with the same event, ref and head fold into one
queued build.

## 6. Report checks: `nipaReportCheck`

```groovy
nipaReportCheck state: 'pending'                    // pending | success | failed
nipaReportCheck server: 'nipa', org: 'acme', project: 'game', mr: 3,
                name: 'jenkins', state: 'success',
                headCommit: env.NIPA_HEAD_COMMIT, detailsUrl: env.BUILD_URL
```

Every argument except `state` is optional and defaults to `NIPA_SERVER` (or
the only configured server), `NIPA_ORG`, `NIPA_PROJECT`, `NIPA_MR_NUMBER`,
`name: 'jenkins'`, `NIPA_HEAD_COMMIT` and `BUILD_URL`. It posts
`{name, state, details_url, head_commit_id}` to
`POST .../merge-requests/{n}/checks`. When the source branch moved past
`headCommit` Nipa answers 409: the step logs a warning and the build goes on
(the new head gets its own `mr.synchronized` build). A rejected token (401),
missing scope (403) or unknown merge request (404) fails the step.

## Jenkinsfile example

The `nipa` binary is on the agent's `PATH` (phase 2 will download it from the
server's CLI URL template). `NIPA_SERVICE_TOKEN` must be a `contents:read`
token; see [CLIENT_GUIDE.md](CLIENT_GUIDE.md#headless-ci-with-a-project-service-token).

```groovy
pipeline {
  agent any
  triggers { nipa(server: 'nipa', org: 'acme', project: 'game') }
  environment { NIPA_SERVICE_TOKEN = credentials('nipa-game-token') }
  stages {
    stage('Checkout') {
      steps {
        script { if (env.NIPA_MR_NUMBER) { nipaReportCheck state: 'pending' } }
        sh '''
          if [ -d game/.nipa ]; then
            cd game && nipa update
          else
            nipa clone ${NIPA_BRANCH:+-b "$NIPA_BRANCH"} https://nipa.example.com/acme/game game
          fi
          if [ -n "$NIPA_TAG" ]; then cd game && nipa switch --tag "$NIPA_TAG"; fi
        '''
      }
    }
    stage('Test') {
      steps { sh 'godot --headless --path game -s res://tests/run_tests.gd' }
    }
  }
  post {
    success { script { if (env.NIPA_MR_NUMBER) { nipaReportCheck state: 'success' } } }
    unsuccessful { script { if (env.NIPA_MR_NUMBER) { nipaReportCheck state: 'failed' } } }
  }
}
```

The checkout builds the branch head at the time `nipa clone`/`update` runs; if
more commits landed after the webhook, the check report for the older
`NIPA_HEAD_COMMIT` is then answered with 409 and only logged.

## Security notes

- The endpoint is unauthenticated by Jenkins (`UnprotectedRootAction`) and
  exempt from CSRF crumbs only for `/nipa-webhook/`; the HMAC signature is the
  authentication. Only `X-Nipa-Signature` covers the body; the delivery id
  header is not signed, so dedupe also keys on a SHA-256 of the body: a
  captured body resent under a fresh delivery id is a duplicate. Nipa
  redelivers the stored payload verbatim, and distinct events always differ in
  the body. A replay still works after the LRU evicts the entry or Jenkins
  restarts, and can at most rebuild the current head. There is no time window,
  because a manual redelivery from Nipa carries the original timestamp.
- Secrets and tokens are read from Jenkins credentials as SYSTEM and never
  logged; API errors carry the status and Nipa's message only.
