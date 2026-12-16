.PHONY: all lint test types dist install herdr uninstall check ci ci-linux check-linux check-bots check-chat eval-bots herdr-check release publish sync-shared sync-upstream check-upstream measure-remote

# Herdr's home: HERDR_APP_HOME when set, as for Herdr itself.
HERDR_HOME ?= $(or $(HERDR_APP_HOME),$(HOME)/.config/herdr-app)
MODS := $(notdir $(wildcard mods/*))
JS := $(shell find mods shared tools -name '*.js' -o -name '*.mjs')
PI_EXTENSIONS := ws/internal/agent/pi-guard.js

all: lint test

node_modules: package-lock.json
	npm ci --no-audit --no-fund
	@touch node_modules

# The installed Herdr's API, for tsc: Herdr rewrites these files when it starts.
types:
	@mkdir -p types
	cp "$(HERDR_HOME)/herdr.d.ts" "$(HERDR_HOME)/gpui-kit.d.ts" types/

lint: node_modules types
	node tools/sync-shared.mjs check
	@for f in $(JS) $(PI_EXTENSIONS); do node --check "$$f" || exit 1; done
	npx tsc -p jsconfig.json
	npx tsc --ignoreConfig --allowJs --checkJs --strict --noEmit --target es2022 --module esnext --moduleResolution bundler tools/pi.d.ts $(PI_EXTENSIONS)
	node --input-type=module -e "import { INSTALL } from './shared/bootstrap.js'; process.stdout.write(INSTALL)" | sh -n
	$(MAKE) -C ws lint
	$(MAKE) -C lspd lint

test:
	node --test mods/ shared/ tools/
	$(MAKE) -C ws test
	$(MAKE) -C lspd test

# Releases for darwin and linux, arm64 and amd64, into dist/.
dist:
	node tools/dist.mjs --all

# Builds this computer's release and installs it as the mods do anywhere.
install:
	node tools/dist.mjs
	node tools/bootstrap.mjs dist

# Development: this checkout's mods and layout into Herdr's home, over the
# copies there (people add them through Herdr's gallery). Keys stay as they are.
herdr:
	@for m in $(MODS); do rsync -a --delete --exclude jsconfig.json --exclude '*.d.ts' --exclude '*.test.js' mods/$$m/ "$(HERDR_HOME)/mods/$$m/" || exit 1; done
	cp layouts/*.json "$(HERDR_HOME)/layouts/"

# A release: dist/ for every platform, and the mods pinned to it (shared/release.js).
# Commit and push, then make publish uploads that dist/ to GitHub.
release: dist
	node tools/release.mjs pin

publish:
	node tools/release.mjs publish

# Before a push: what GitHub's tests (.github/workflows/test.yml) would say of the last
# commit. ci runs them here, ci-linux in an Ubuntu container (docker).
ci:
	node tools/ci.mjs

ci-linux:
	node tools/ci.mjs linux

# The Linux releases in containers (docker): the install herdr-tools install -on does,
# the CLIs, the mods' command under dash, Node and the language servers.
check-linux: dist
	cd ws && HERDR_TOOLS_DIST="$(CURDIR)/dist" go test -count=1 -run Container -v -timeout 25m ./internal/install

# Bots end to end with hc 0.1.23 and Python 3.9+. Uses a private core, HOME and test agents.
check-bots:
	cd ws && python3 -Bu integration/bots.py

# macOS, private core, real Codex and Claude Code with a loopback provider.
check-chat:
	cd ws && python3 -Bu integration/chat_cli.py
	cd ws && python3 -Bu integration/chat_agents.py

# Live memory prompt checks: make eval-bots AGENT=codex or AGENT=claude.
eval-bots:
	cd ws && BOTS_AGENT="$(or $(AGENT),codex)" go test -tags botevals -v -count=1 -timeout 45m ./internal/botevals

uninstall:
	"$(HOME)/.local/bin/herdr-tools" uninstall

# What a machine from `hc machine ls` costs the mods: make measure-remote M=box [R=/path/to/repo]
measure-remote:
	node tools/measure-remote.mjs "$(M)" $(if $(R),"$(R)")

herdr-check:
	@for m in $(MODS); do herdr-app check "$(HERDR_HOME)/mods/$$m" || exit 1; done

check: lint test install herdr check-upstream herdr-check
	"$(HOME)/.local/bin/herdr-tools" doctor

# Copies shared/ into the mods that use it (shared/manifest.json).
sync-shared:
	node tools/sync-shared.mjs write

# After a Herdr update: copy the shipped mods into their clones again (forks:
# merge Herdr's changes into them), then check and install.
sync-upstream:
	node tools/vendor.mjs sync
	$(MAKE) check

# Exit 1 when Herdr's shipped mods differ from the clones' snapshots.
check-upstream:
	node tools/vendor.mjs check
