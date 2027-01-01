SQLC       ?= go run github.com/sqlc-dev/sqlc/cmd/sqlc@latest
MIGRATE_CMD := go run ./cmd/migrate
MIGRATE_EE_CMD := go run ./ee/cmd/migrate
DSN        ?= nipa.db
MIGRATIONS_DIR := db/migrations
POSTGRES_MIGRATIONS_DIR := ee/db/migrations/postgres
mb         ?= 256
gb         ?= 1
MARKETING_DIR ?= ../nipa-web

VERSION    ?= $(shell git describe --tags --match 'v*' --always --dirty 2>/dev/null)
REVISION   ?= $(shell git rev-parse --short HEAD 2>/dev/null)
LDFLAGS    := $(if $(VERSION),-X 'github.com/nipalab/nipa/internal/version.Version=$(VERSION)') \
              $(if $(REVISION),-X 'github.com/nipalab/nipa/internal/version.Revision=$(REVISION)')

.PHONY: sqlc mock migrate-up migrate-down migrate-up-postgres migrate-down-postgres migrate-create build build-all build-server build-server-ee build-client test test-ee test-client test-client-ee test-client-both unity-test unity-check unity-meta unity-pack vscode-test vscode-pack jenkins-test jenkins-build godot-test godot-build godot-pack lint web web-dev web-install desktop desktop-dev desktop-release desktop-test desktop-screenshots marketing-dist bench-upload bench-delta bench-download bench-scale bench-scale-files bench-scale-files-ee bench-manifest bench-small-change bench-small-update bench-small-commands bench-mr bench-mr-ee bench-blame bench-blame-ee bench-everyday-ee bench-unit fuzz load-test release release-server release-jenkins release-vscode release-godot release-unity

GOLANGCI_LINT_IMAGE ?= docker.io/golangci/golangci-lint:latest
GCOVR ?= gcovr
GODOT_JOBS ?= $(shell nproc 2>/dev/null || echo 4)
GODOT_PLUGIN_VERSION ?= $(shell sed -n 's/^version="\(.*\)"/\1/p' plugins/godot/addons/nipa/plugin.cfg)
UNITY_PACKAGE := plugins/unity/com.nipalab.nipa
UNITY_PACKAGE_VERSION ?= $(shell sed -n 's/^  "version": "\(.*\)",/\1/p' $(UNITY_PACKAGE)/package.json)

## Generate Go code from SQL queries via sqlc.
sqlc:
	$(SQLC) generate

## Regenerate all gomock mocks declared via //go:generate directives.
mock:
	go generate ./...

## Apply all pending sqlite migrations. Override DSN=... to point at another database file.
migrate-up:
	$(MIGRATE_CMD) -dialect sqlite3 -dsn $(DSN) -action up

## Revert all applied sqlite migrations. Override DSN=... to point at another database file.
migrate-down:
	$(MIGRATE_CMD) -dialect sqlite3 -dsn $(DSN) -action down

## Apply all pending postgres migrations, e.g. `make migrate-up-postgres DSN=postgres://...`.
migrate-up-postgres:
	$(MIGRATE_EE_CMD) -dsn "$(DSN)" -action up

## Revert all applied postgres migrations, e.g. `make migrate-down-postgres DSN=postgres://...`.
migrate-down-postgres:
	$(MIGRATE_EE_CMD) -dsn "$(DSN)" -action down

## Create a new pair of up/down migration files for both dialects, e.g. `make migrate-create name=add_users`.
migrate-create:
	@test -n "$(name)" || (echo "usage: make migrate-create name=<migration_name>" && exit 1)
	@ts=$$(date +%Y%m%d%H%M%S); \
	for dir in "$(MIGRATIONS_DIR)/sqlite" "$(POSTGRES_MIGRATIONS_DIR)"; do \
		touch "$$dir/$${ts}_$(name).up.sql" "$$dir/$${ts}_$(name).down.sql"; \
		echo "created $$dir/$${ts}_$(name).up.sql and .down.sql"; \
	done

build-server:
	go build -ldflags "$(LDFLAGS)" -o bin/nipad ./cmd/nipad

build-server-ee:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/nipad-ee ./ee/cmd/nipad

build-client:
	go build -ldflags "$(LDFLAGS)" -o bin/nipa ./cmd/nipa

## Install web UI dependencies (first time, or after changes to web/package.json).
web-install:
	cd web && npm install

## Build the Astro marketing site (nipa-web) and sync it into
## ee/web/marketing/dist for the embedded fallback. The production site is
## Netlify behind the Caddy proxy and needs no rebuild.
marketing-dist:
	@test -n "$(MARKETING_DIR)" || (echo "usage: make marketing-dist MARKETING_DIR=/path/to/nipa-web" && exit 1)
	@test -f "$(MARKETING_DIR)/package.json" || (echo "marketing repo not found at $(MARKETING_DIR)" && exit 1)
	cd "$(MARKETING_DIR)" && npm install && MARKETING_BASE=/web/ npm run build
	rsync -a --delete "$(MARKETING_DIR)/dist/" ee/web/marketing/dist/
	@test -f ee/web/marketing/dist/index.html

## Build the web UI into web/server/dist, embedded into the nipad binary via go:embed.
web:
	cd web && npm run build

## Run the Vite dev server: proxies /docs and /api to a running nipad
## (default http://localhost:6745, override with NIPA_SERVER_URL).
web-dev:
	cd web && npm run dev

## Desktop app (desktop/, nested Go module). Needs the wails3 CLI:
## cd desktop && go -C build/tools install tool (add -tags gtk3 on
## Linux hosts that only ship WebKitGTK 4.1). The nipa CLI is copied next to
## the app binary, which is where the app looks for it to start the daemon.
desktop: build-client
	cd desktop && wails3 build
	cp bin/nipa desktop/bin/nipa

## Run the desktop app with hot reload against the freshly built nipa CLI.
desktop-dev: build-client
	cd desktop && NIPA_BIN=$(CURDIR)/bin/nipa wails3 dev

## Release artifacts for this OS into desktop/bin/release (update archive +
## installers); see docs/DESKTOP.md "Packaging and updates".
desktop-release:
	cd desktop && NIPA_RELEASE_VERSION=$(VERSION) wails3 task release

## Desktop Go + frontend tests (typecheck, vitest).
desktop-test:
	cd desktop && wails3 task test

## Capture the desktop GUI against fixture data into the marketing site
## (both themes, converted to WebP with ImageMagick: `name.webp` is dark and
## `name-light.webp` is light; SCREENSHOTS_OUT, default ../nipa-web/public/screenshots;
## needs Chromium, see docs/DESKTOP.md).
SCREENSHOTS_OUT ?= ../../../nipa-web/public/screenshots
desktop-screenshots:
	cd desktop/frontend && (NIPA_DEMO=1 npx vite & echo $$! > .demo.pid); \
	until curl -sf http://127.0.0.1:9245 >/dev/null; do sleep 0.5; done; \
	npm run screenshots -- --out $(SCREENSHOTS_OUT); status=$$?; \
	kill `cat .demo.pid`; rm -f .demo.pid; \
	if [ $$status -eq 0 ]; then \
	  for f in $(SCREENSHOTS_OUT)/*-dark.png; do magick "$$f" -resize 2400x -quality 82 "$${f%-dark.png}.webp" && rm "$$f"; done; \
	  for f in $(SCREENSHOTS_OUT)/*-light.png; do magick "$$f" -resize 2400x -quality 82 "$${f%.png}.webp" && rm "$$f"; done; \
	fi; \
	exit $$status

## Build the free server including the web UI.
build: web build-server build-client

## Build both the free and enterprise servers including the web UI.
build-all: build build-server-ee

define check-release-args
	@test -n "$(version)" || (echo "usage: make $@ version=vYY.MM.N" && exit 1)
	@echo "$(version)" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$$' || (echo "version must look like vX.Y.Z (got '$(version)')" && exit 1)
	@git diff-index --quiet HEAD -- || (echo "working tree is dirty; commit or stash first" && exit 1)
endef

define check-release-version
	$(check-release-args)
	@for t in "$(version)" "server-$(version)"; do if git rev-parse -q --verify "refs/tags/$$t" >/dev/null; then echo "tag $$t already exists"; exit 1; fi; done
endef

## Tag a full release on a clean HEAD, e.g. `make release version=v26.11.2`
## (client + free server binaries, desktop app, production deploy).
release:
	$(check-release-version)
	git tag -a "$(version)" -m "Release $(version)"
	@echo "created tag $(version); publish it with: git push origin $(version)"

## Tag a server-only release on a clean HEAD, e.g. `make release-server
## version=v26.11.3`: deploys nipad-ee to production, no GitHub release.
release-server:
	$(check-release-version)
	git tag -a "server-$(version)" -m "Server release $(version)"
	@echo "created tag server-$(version); publish it with: git push origin server-$(version)"

## Tag a Jenkins plugin release on a clean HEAD, e.g. `make release-jenkins
## version=v0.2.0`: jenkins-release.yml builds nipa-jenkins-0.2.0.hpi from the
## jenkins-v0.2.0 tag and attaches it to that tag's GitHub release. Plugin
## versions are independent of the v* product versions (git describe and the
## v* release workflows match 'v*' only, so jenkins-v* tags never leak into them).
release-jenkins:
	$(check-release-args)
	@if git rev-parse -q --verify "refs/tags/jenkins-$(version)" >/dev/null; then echo "tag jenkins-$(version) already exists"; exit 1; fi
	git tag -a "jenkins-$(version)" -m "Jenkins plugin release $(version)"
	@echo "created tag jenkins-$(version); publish it with: git push origin jenkins-$(version)"

## Tag a VS Code extension release on a clean HEAD, e.g. `make release-vscode
## version=v0.3.0`: vscode-release.yml tests the extension, packs
## nipa-0.3.0.vsix from the code-v0.3.0 tag and attaches it to that tag's
## GitHub release (plus the VS Code Marketplace when VSCE_PAT exists). Extension
## versions are independent of the v* product versions (code-v* tags do not
## match v*).
release-vscode:
	$(check-release-args)
	@want="$${version#v}"; \
	v=$$(python3 -c 'import json; print(json.load(open("plugins/vscode/package.json"))["version"])'); \
	c=$$(sed -n 's/^## \(.*\)$$/\1/p' plugins/vscode/CHANGELOG.md | head -1); \
	if [ "$$v" != "$$want" ] || [ "$$c" != "$$want" ]; then \
		echo "plugins/vscode/package.json ($$v) and CHANGELOG.md ($$c) must both name $$want"; exit 1; \
	fi
	@if git rev-parse -q --verify "refs/tags/code-$(version)" >/dev/null; then echo "tag code-$(version) already exists"; exit 1; fi
	git tag -a "code-$(version)" -m "VS Code extension release $(version)"
	@echo "created tag code-$(version); publish it with: git push origin code-$(version)"

## Tag a Godot plugin release on a clean HEAD, e.g. `make release-godot
## version=v0.1.0`: godot-release.yml builds every editor library from the
## godot-v0.1.0 tag and attaches nipa-godot-v0.1.0.zip to that tag's GitHub
## release. A version such as v0.1.0-rc1 becomes a prerelease and may leave the
## changelog at "Unreleased". Plugin versions are independent of the v* product
## versions (godot-v* tags do not match v*).
release-godot:
	$(check-release-args)
	@want="$${version#v}"; \
	h=$$(sed -n 's/.*kPluginVersion = "\(.*\)";/\1/p' plugins/godot/core/version.h); \
	if [ "$(GODOT_PLUGIN_VERSION)" != "$$want" ] || [ "$$h" != "$$want" ]; then \
		echo "plugins/godot/addons/nipa/plugin.cfg ($(GODOT_PLUGIN_VERSION)) and core/version.h ($$h) must both name $$want"; exit 1; \
	fi; \
	case "$$want" in *-*) exit 0 ;; esac; \
	c=$$(sed -n 's/^## \(.*\)$$/\1/p' plugins/godot/CHANGELOG.md | head -1); \
	if [ "$$c" != "$$want" ]; then \
		echo "plugins/godot/CHANGELOG.md ($$c) must name $$want"; exit 1; \
	fi
	@if git rev-parse -q --verify "refs/tags/godot-$(version)" >/dev/null; then echo "tag godot-$(version) already exists"; exit 1; fi
	git tag -a "godot-$(version)" -m "Godot plugin release $(version)"
	@echo "created tag godot-$(version); publish it with: git push origin godot-$(version)"

## Tag a Unity package release on a clean HEAD, e.g. `make release-unity
## version=v0.1.0`: unity-release.yml tests and packs
## com.nipalab.nipa-0.1.0.tgz from the unity-v0.1.0 tag and attaches it to that
## tag's GitHub release; the same tag is the git URL users install from. A
## version such as v0.1.0-rc.1 becomes a prerelease and may leave the changelog
## at "Unreleased". Package versions are independent of the v* product versions
## (unity-v* tags do not match v*).
release-unity:
	$(check-release-args)
	@go run ./tests/cmd/unitypkg release "$(version)" $(UNITY_PACKAGE)
	@if [ -n "$$(git status --porcelain -- $(UNITY_PACKAGE))" ]; then echo "$(UNITY_PACKAGE) has files that are not committed:"; git status --short -- $(UNITY_PACKAGE); exit 1; fi
	@go run ./tests/cmd/unitypkg check $(UNITY_PACKAGE)
	@if git rev-parse -q --verify "refs/tags/unity-$(version)" >/dev/null; then echo "tag unity-$(version) already exists"; exit 1; fi
	git tag -a "unity-$(version)" -m "Unity package release $(version)"
	@echo "created tag unity-$(version); publish it with: git push origin unity-$(version)"

proto:
	protoc --go_out=internal/grpc --go-grpc_out=internal/grpc internal/grpc/proto/server.proto
	protoc -I . --go_out=internal/client/grpc --go-grpc_out=internal/client/grpc \
		--go_opt=Minternal/grpc/proto/server.proto=github.com/nipalab/nipa/internal/grpc/pb \
		--go-grpc_opt=Minternal/grpc/proto/server.proto=github.com/nipalab/nipa/internal/grpc/pb \
		internal/client/grpc/proto/daemon.proto

## Run all tests (requires Docker for testcontainers-backed repository tests).
test:
	go test ./... -v

## Run the Enterprise Edition tests (requires Docker for testcontainers).
test-ee:
	go test ./ee/... -v

## Run the Unity plugin Editor/Core tests with coverage (needs the .NET SDK).
unity-test:
	dotnet test plugins/unity/dotnet --collect "XPlat Code Coverage"

## Check the Unity package's .meta files (missing, orphan, bad or duplicate GUID).
unity-check:
	go run ./tests/cmd/unitypkg check $(UNITY_PACKAGE)

## Create the .meta files of newly added Unity package files; existing ones (and
## their GUIDs, which are permanent) are never changed.
unity-meta:
	go run ./tests/cmd/unitypkg fix $(UNITY_PACKAGE)

## Build the Unity package tarball into bin/ (needs npm) and check its .meta files.
unity-pack:
	mkdir -p bin
	cd $(UNITY_PACKAGE) && npm pack --pack-destination ../../../bin
	go run ./tests/cmd/unitypkg check -tarball bin/com.nipalab.nipa-$(UNITY_PACKAGE_VERSION).tgz $(UNITY_PACKAGE)

## Run the VS Code extension tests with the 80% coverage gate (needs Node 20+).
vscode-test:
	cd plugins/vscode && npm ci && npm run lint && npm test

## Jenkins plugin: unit + JenkinsRule tests, SpotBugs and the JaCoCo 80% line gate.
jenkins-test:
	cd plugins/jenkins && ./mvnw -B verify

## Build the Jenkins plugin .hpi into bin/nipa-jenkins.hpi (tests skipped; run jenkins-test).
jenkins-build:
	mkdir -p bin
	cd plugins/jenkins && ./mvnw -B -DskipTests -Dspotbugs.skip=true -Djacoco.skip=true package
	cp plugins/jenkins/target/nipa.hpi bin/nipa-jenkins.hpi

## Build the VS Code extension .vsix into bin/.
vscode-pack:
	mkdir -p bin
	cd plugins/vscode && npm ci && npm run package

## Build and test the Godot plugin core (needs CMake >= 3.24, a C++17 compiler and gcovr).
## Branches gcov puts on lines holding only closing braces/parens are temporaries'
## cleanup edges of the expression above them, not source decisions, so they are excluded.
godot-test:
	cmake -S plugins/godot -B plugins/godot/build -DCMAKE_BUILD_TYPE=Debug -DNIPA_COVERAGE=ON -DNIPA_BUILD_EXTENSION=OFF
	cmake --build plugins/godot/build --target nipa_core_tests -j $(GODOT_JOBS)
	cd plugins/godot/build && ctest --output-on-failure
	$(GCOVR) -r . --filter 'plugins/godot/core/' --exclude 'plugins/godot/core/tests/' --exclude-throw-branches --exclude-unreachable-branches --exclude-branches-by-pattern '^\s*[})]+;?\s*$$' --fail-under-line 80 --print-summary --sonarqube plugins/godot/coverage.xml plugins/godot/build

## Build the Godot GDExtension for the host platform (fetches godot-cpp 4.4).
godot-build:
	cmake -S plugins/godot -B plugins/godot/build-ext -DCMAKE_BUILD_TYPE=Release -DNIPA_BUILD_TESTS=OFF -DNIPA_BUILD_EXTENSION=ON
	cmake --build plugins/godot/build-ext -j $(GODOT_JOBS)

## Zip addons/nipa with the editor libraries present in bin/ (run godot-build first).
godot-pack:
	plugins/godot/tools/pack.sh $(GODOT_PLUGIN_VERSION) bin/nipa-godot-v$(GODOT_PLUGIN_VERSION).zip

## Run the client e2e suite against the free server (see tests/README.md).
test-client:
	tests/run.sh free

## Run the client e2e suite against the enterprise server (starts postgres + minio).
test-client-ee:
	tests/run.sh ee

## Run the client e2e suite against both servers, free first.
test-client-both:
	tests/run.sh both

## Measure upload throughput with NIPA_BENCH_MB MiB files (e.g. make bench-upload mb=512).
bench-upload:
	NIPA_BENCH_MB=$(mb) go test ./internal/e2e -run TestEndToEnd_UploadThroughput -v -count=1

## Re-push a NIPA_BENCH_MB MiB binary after a 64 KiB edit and report the delta traffic (e.g. make bench-delta mb=512).
bench-delta:
	NIPA_BENCH_MB=$(mb) go test ./internal/e2e -run TestEndToEnd_DeltaPush -v -count=1

## Measure clone/download throughput with NIPA_BENCH_MB MiB files (e.g. make bench-download mb=512).
bench-download:
	NIPA_BENCH_MB=$(mb) go test ./internal/e2e -run TestEndToEnd_CloneThroughput -v -count=1

## Push and clone one NIPA_BENCH_GB GiB file, reporting peak heap against the file size (e.g. make bench-scale gb=2).
bench-scale:
	NIPA_BENCH_GB=$(gb) go test ./internal/e2e -run TestEndToEnd_GBScaleMemoryCeiling -v -count=1

## Wide-tree scale on SQLite: push, manifest, diff, ApplyPush and SaveTree for N files (e.g. make bench-scale-files files=10000).
bench-scale-files:
	NIPA_BENCH_FILES=$(files) go test ./internal/e2e -run TestEndToEnd_WideTreeScale -v -count=1
	NIPA_BENCH_FILES=$(files) go test ./internal/repository/sqlite -run ApplyPushScale -v -count=1
	go test ./internal/client/localrepo -run '^$$' -bench SaveTree -benchtime=5x -benchmem

## Wide-tree scale on postgres + MinIO (needs Docker): push, manifest, diff and ApplyPush for N files.
bench-scale-files-ee:
	NIPA_BENCH_FILES=$(files) go test ./ee/e2e -run TestEnterpriseWideTreeScale -v -count=1
	NIPA_BENCH_FILES=$(files) go test ./ee/repository/postgres -run 'TestPushRepositorySuite/TestApplyPushScale' -v -count=1

## Full-manifest load, per-directory walk vs level-batched loader, on a ~1,650-directory / ~100k-file tree: SQLite, then postgres (needs Docker).
bench-manifest:
	go test ./internal/usecase -run '^$$' -bench BenchmarkLoadTreeManifest -benchtime=5x -benchmem
	NIPA_BENCH_TREE_LEAVES=40 go test ./ee/repository/postgres -run 'TestBranchRepositorySuite/TestManifestLoadScale' -v -count=1

## Client-side cost of `nipa add` and `nipa push` of one file in a working copy of N tracked files (e.g. make bench-small-change files=100000).
bench-small-change:
	NIPA_BENCH_FILES=$(files) go test ./internal/client/usecase -run TestSmallChangeScale -v -count=1

## `nipa update` and `nipa switch` across a handful of changed files in a clone of N files, full manifest vs delta manifest, split into server/transfer and client-local time (e.g. make bench-small-update files=100000).
bench-small-update:
	NIPA_BENCH_FILES=$(files) go test ./internal/e2e -run TestEndToEnd_SmallUpdateScale -v -count=1 -timeout 60m

## Lock, unlock, push of 1 and 20 files, switch 20 files apart and blame in a clone of N files, before/after the scoped reads and the one-scan prune, with time, allocations, peak heap and the whole-clone reads (e.g. make bench-small-commands files=100000).
bench-small-commands:
	NIPA_BENCH_FILES=$(files) go test ./internal/e2e -run TestEndToEnd_SmallCommandScale -v -count=1 -timeout 60m

## Merge request diff, check, detail, create and every merge strategy on a 1,676-directory tree of N files, 20 files changed on the source: SQLite (e.g. make bench-mr files=100000).
bench-mr:
	NIPA_BENCH_FILES=$(files) go test ./internal/e2e -run TestEndToEnd_MergeRequestScale -v -count=1 -timeout 60m

## The same on postgres + MinIO (needs Docker).
bench-mr-ee:
	NIPA_BENCH_FILES=$(files) go test ./ee/e2e -run TestEnterpriseMergeRequestScale -v -count=1 -timeout 60m

## Per-path history (blame's server step, file and folder history) over 500 commits on a 1,676-directory tree of N files, plus the write cost of a 20-file push and merge: SQLite (e.g. make bench-blame files=100000).
bench-blame:
	NIPA_BENCH_FILES=$(files) go test ./internal/e2e -run TestEndToEnd_BlameScale -v -count=1 -timeout 60m

## The same on postgres + MinIO (needs Docker).
bench-blame-ee:
	NIPA_BENCH_FILES=$(files) go test ./ee/e2e -run TestEnterpriseBlameScale -v -count=1 -timeout 60m

## The load test's everyday mix (branches, log, manifest, update, switch, lock, push, unlock, sparse clone) by 8 and 32 closed-loop clients on one project of N files and H commits, with per-operation statements and database time from pg_stat_statements when the extension is loaded (needs Docker; e.g. make bench-everyday-ee files=100000 history=3000).
bench-everyday-ee:
	NIPA_BENCH_FILES=$(files) NIPA_BENCH_HISTORY=$(or $(history),3000) go test ./ee/e2e -run TestEnterpriseEverydayMixScale -v -count=1 -timeout 120m

## Run the package micro-benchmarks (chunker, diff, treehash).
bench-unit:
	go test ./internal/chunker ./internal/diff ./internal/treehash -run '^$$' -bench=. -benchmem

FUZZTIME ?= 10s

## Run every fuzz target for FUZZTIME each (e.g. make fuzz FUZZTIME=1m). Seed corpora also run in plain `go test`.
fuzz:
	go test ./internal/chunker -run '^$$' -fuzz '^FuzzEncodeDecodeRoundTrip$$' -fuzztime $(FUZZTIME)
	go test ./internal/diff -run '^$$' -fuzz '^FuzzLinesScript$$' -fuzztime $(FUZZTIME)
	go test ./internal/merge -run '^$$' -fuzz '^FuzzMergeTextUnchangedSide$$' -fuzztime $(FUZZTIME)
	go test ./internal/client/ignore -run '^$$' -fuzz '^FuzzCompileAndMatch$$' -fuzztime $(FUZZTIME)
	go test ./internal/client/domain -run '^$$' -fuzz '^FuzzParseNipaUrl$$' -fuzztime $(FUZZTIME)

## Run load scenarios against a running server (e.g. make load-test args='-scenario push -clients 16').
load-test:
	go run ./tests/load $(args)

## Lint the code via golangci-lint's Docker image.
lint:
	docker run --rm -v $(CURDIR):/app -w /app $(GOLANGCI_LINT_IMAGE) golangci-lint run ./...
