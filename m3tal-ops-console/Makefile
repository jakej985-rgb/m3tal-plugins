.PHONY: all build build-go build-ui test test-ipc test-security clean docker-build

GOTMPDIR ?= $(HOME)/.cache/tmp
BINARY_NAME = m3tal-ops-console
SRC_DIR = src
UI_DIR = ui
BIN_DIR = bin
VERSION := $(shell grep -m1 'version:' plugin.yaml | sed 's/.*version:[[:space:]]*"\?\([^"]*\)"\?/\1/')

all: build

build:
	@if [ ! -f "$(UI_DIR)/dist/index.html" ] || [ "$(REBUILD_UI)" = "1" ]; then \
		$(MAKE) build-ui; \
	fi
	@$(MAKE) build-go

build-ui:
	@echo "🎨 Building Ops Console UI..."
	@if [ ! -d "$(UI_DIR)/node_modules" ]; then \
		npm --prefix $(UI_DIR) ci || npm --prefix $(UI_DIR) install; \
	fi
	@npm --prefix $(UI_DIR) run build
	@echo "✅ Built $(UI_DIR)/dist"

build-go:
	@mkdir -p $(GOTMPDIR) $(BIN_DIR)
	@echo "🔨 Compiling $(BINARY_NAME)..."
	@cd $(SRC_DIR) && GOTMPDIR=$(GOTMPDIR) CGO_ENABLED=0 GOAMD64=v1 go build -ldflags="-s -w -X github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/health.Version=$(VERSION)" -o ../$(BIN_DIR)/$(BINARY_NAME) .
	@echo "✅ Built $(BIN_DIR)/$(BINARY_NAME)"

test:
	@mkdir -p $(GOTMPDIR)
	@echo "🧪 Running Go unit, integration, security, and sandbox tests..."
	@cd $(SRC_DIR) && GOTMPDIR=$(GOTMPDIR) go test -race -v ./...

test-security:
	@mkdir -p $(GOTMPDIR)
	@echo "🛡️ Running security & sandbox test suites..."
	@cd $(SRC_DIR) && GOTMPDIR=$(GOTMPDIR) go test -race -v ./tests/security/... ./tests/sandbox/...

test-ipc: build-go
	@echo "🔌 Testing JSON-RPC 2.0 stdio handshake..."
	@INIT_RESP=$$(printf '{"jsonrpc":"2.0","id":1,"method":"m3tal.init"}\n' | ./$(BIN_DIR)/$(BINARY_NAME) --stdio-only); \
	if echo "$$INIT_RESP" | grep -q '"name":"ops-console"'; then \
		echo "  ✓ Handshake (m3tal.init): SUCCESS"; \
	else \
		echo "  ✗ Handshake (m3tal.init): FAILED ($$INIT_RESP)"; exit 1; \
	fi
	@echo "📊 Testing telemetry collection..."
	@COLLECT_RESP=$$(printf '{"jsonrpc":"2.0","id":2,"method":"m3tal.collect"}\n' | ./$(BIN_DIR)/$(BINARY_NAME) --stdio-only); \
	if echo "$$COLLECT_RESP" | grep -q '"status":'; then \
		echo "  ✓ Collector (m3tal.collect): SUCCESS"; \
	else \
		echo "  ✗ Collector (m3tal.collect): FAILED ($$COLLECT_RESP)"; exit 1; \
	fi
	@echo "⚡ Testing action dispatch (health_check & issue_session_ticket)..."
	@ACTION_RESP=$$(printf '{"jsonrpc":"2.0","id":3,"method":"m3tal.action","params":{"action_id":"health_check","args":{}}}\n' | ./$(BIN_DIR)/$(BINARY_NAME) --stdio-only); \
	if echo "$$ACTION_RESP" | grep -q '"success":true'; then \
		echo "  ✓ Action (m3tal.action): SUCCESS"; \
	else \
		echo "  ✗ Action (m3tal.action): FAILED ($$ACTION_RESP)"; exit 1; \
	fi
	@echo "🛑 Testing graceful shutdown..."
	@SHUTDOWN_RESP=$$(printf '{"jsonrpc":"2.0","id":4,"method":"m3tal.shutdown"}\n' | ./$(BIN_DIR)/$(BINARY_NAME) --stdio-only); \
	if echo "$$SHUTDOWN_RESP" | grep -q '"status":"ok"'; then \
		echo "  ✓ Shutdown (m3tal.shutdown): SUCCESS"; \
	else \
		echo "  ✗ Shutdown (m3tal.shutdown): FAILED ($$SHUTDOWN_RESP)"; exit 1; \
	fi
	@echo "✅ All IPC tests passed!"

docker-build:
	@docker build -f packaging/Dockerfile -t m3tal-ops-console:latest .

clean:
	@rm -rf $(BIN_DIR) $(UI_DIR)/dist
