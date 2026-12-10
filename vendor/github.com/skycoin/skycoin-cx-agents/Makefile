.DEFAULT_GOAL := help
.PHONY: generate cx cx-opcount cx-wasm tools workflow webgui webgui-check deskrunner server vet test-go test test-wasm test-tui test-tetris cx-tetris tetris replay replay-results check-names check-file-names check help

export GOWORK := off
BUILD := build/microagents
TINYGO ?= tinygo
CX_PACKAGE := github.com/skycoin/skycoin-cx

cx: ## Build cx at the skycoin-cx version go.mod pins into build/microagents/cx
	go build -o $(BUILD)/cx $(CX_PACKAGE)

cx-opcount: ## Build cx with -tags cxopcount, which prints the operations each loop ran, into build/microagents/cx-opcount
	go build -tags cxopcount -o $(BUILD)/cx-opcount $(CX_PACKAGE)

cx-wasm: ## Build cx for js/wasm at the pinned version into build/microagents/cx.wasm
	GOOS=js GOARCH=wasm go build -o $(BUILD)/cx.wasm $(CX_PACKAGE)

tools: ## Build backendstore and codingbench (one program) into build/microagents
	go build -o $(BUILD)/backendstore ./microagents-cx.tools
	cp $(BUILD)/backendstore $(BUILD)/codingbench

workflow: ## Build the native role launcher into build/microagents/cx-role (macOS/Linux)
	go build -o $(BUILD)/cx-role ./native-workflow-main-go

webgui: ## Build the web GUI with TinyGo into agentserver-go/webgui/agent-server.wasm.gz, committed and built into the server
	mkdir -p build
	$(TINYGO) build -target wasm -no-debug -o build/agent-server.wasm ./agent-server-webgui-main-go
	gzip -9 -n -c build/agent-server.wasm > agentserver-go/webgui/agent-server.wasm.gz
	install -m 644 "$$($(TINYGO) env TINYGOROOT)/targets/wasm_exec.js" agentserver-go/webgui/wasm_exec.js

webgui-check: ## Check that the committed web GUI is what make webgui builds, the TinyGo build being reproducible
	mkdir -p build
	gzip -dc agentserver-go/webgui/agent-server.wasm.gz > build/agent-server.committed.wasm
	$(MAKE) webgui
	cmp build/agent-server.committed.wasm build/agent-server.wasm
	git diff --exit-code agentserver-go/webgui/wasm_exec.js

deskrunner: ## Build the desk cx runner, cx-agent in the skywire wasm visor desk, into build/microagents/deskrunner.wasm
	GOOS=js GOARCH=wasm go build -trimpath -ldflags=-s -o $(BUILD)/deskrunner.wasm ./t1-cx-tools-deskrunner

server: webgui ## Build agent-server with the GUI built in, and agent-server-cli, into build/agent-server
	go build -o build/agent-server/agent-server ./agent-server-main-go
	go build -o build/agent-server/agent-server-cli ./agent-server-cli-main-go

vet: ## Run go vet on the module, and on the web GUI and the desk cx runner for js/wasm
	go vet ./...
	GOOS=js GOARCH=wasm go vet ./agent-server-webgui-main-go ./t1-cx-tools-deskrunner

test-go: cx tools ## Run Go tests, including native role integration with the pinned cx and backendstore
	go test ./...

test: ## Run every agent test with run-tests.sh on native cx (CX= or SKYCOIN_CX_DIR= name another cx)
	sh microagents-cx.tools/run-tests.sh

test-wasm: cx-wasm ## Run every agent test on cx.wasm under Node, and the desk cx runner's tests
	CX=microagents-cx.tools/cx-wasm.sh CX_WASM=$(BUILD)/cx.wasm sh microagents-cx.tools/run-tests.sh
	GOOS=js GOARCH=wasm go test -exec="$$(go env GOROOT)/lib/wasm/go_js_wasm_exec" ./t1-cx-tools-deskrunner

test-tui: ## Replay each agent through cx-tui and compare the output
	sh t0-cxtui-cx.tools/run-tests.sh

cx-tetris: ## Build cx-tetris, cx with the tcell library of github.com/0magnet/cx-tcell, into build/microagents/cx-tetris
	go build -o $(BUILD)/cx-tetris ./t0-cx-tools-cxtetris

tetris: cx-tetris ## Play the CX Tetris on the terminal, ++seed=N in ARGS picks the game
	cd t0-tetris-cx && ../$(BUILD)/cx-tetris --enable=file,cipher,tcell,clock . ++screen=terminal $(ARGS)

test-tetris: ## Replay the CX Tetris against the Go reference, play one game live and replay it twice, play two on a simulated tcell screen, and run the reload equivalence test
	sh t0-tetris-cx.tools/run-tests.sh
	sh t0-tetris-cx.tools/reload-tests.sh

replay: ## Replay the scripted stub runs of the coding benchmark only
	TESTS=codingbench/ sh microagents-cx.tools/run-tests.sh

replay-results: ## Replay every live model run of codingbench-cx.results without a model, after make test built cx and the C references (slow, not in CI)
	@test -x $(BUILD)/zclaw-before || { echo "run make test first, it builds the C references"; exit 1; }
	@set -e; for f in codingbench-cx.results/*.results.md; do \
		run=$$(basename $$f .results.md); echo "replay $$run"; \
		$(BUILD)/codingbench -mode replay -run $$run -cx $(CURDIR)/$(BUILD)/cx -backendstore $(CURDIR)/$(BUILD)/backendstore -status $(BUILD)/replay-$$run.txt; \
	done

check-names: ## Check the Go names against the Naming section of AGENTS.md, see naming-rule-exceptions.txt
	go run github.com/skycoin/skycoin-cx/t0-cx-tools-names -check naming-rule-exceptions.txt .

check-file-names: ## Check that every Go file is named in hyphen-joined words after what it declares, see go-file-name-allowlist.txt
	sh go-file-name-check.sh

check: webgui-check vet check-names check-file-names test-go test test-wasm test-tui test-tetris ## Everything CI runs on linux

help: ## Show this help
	@awk -F':.*## ' '/^[a-z-]+:.*## / { printf "%-10s %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

generate: ## Write the reflection-free JSON methods of the API and trace types again
	cd agent-server-api-go && go generate ./
	cd agenttrace-go && go generate ./
