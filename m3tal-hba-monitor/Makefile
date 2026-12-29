.PHONY: all build test test-ipc test-ui audit clean

GOTMPDIR ?= $(HOME)/.cache/tmp
BINARY_NAME = m3tal-hba-monitor
SRC_DIR = src
BIN_DIR = bin
VERSION := $(shell grep -m1 'version:' plugin.yaml | sed 's/.*version:[[:space:]]*"\?\([^"]*\)"\?/\1/')

all: build

build:
	@mkdir -p $(GOTMPDIR) $(BIN_DIR)
	@echo "🔨 Compiling $(BINARY_NAME)..."
	@cd $(SRC_DIR) && GOTMPDIR=$(GOTMPDIR) CGO_ENABLED=0 GOAMD64=v1 go build \
		-ldflags="-s -w -X main.PluginVersion=$(VERSION)" -o ../$(BIN_DIR)/$(BINARY_NAME) .
	@echo "✅ Built $(BIN_DIR)/$(BINARY_NAME)"

test:
	@mkdir -p $(GOTMPDIR)
	@echo "🧪 Running unit tests..."
	@cd $(SRC_DIR) && GOTMPDIR=$(GOTMPDIR) go test -v ./...

test-ipc: build
	@echo "🔌 Testing JSON-RPC 2.0 stdio handshake..."
	@INIT_RESP=$$(echo '{"jsonrpc":"2.0","id":1,"method":"m3tal.init"}' | ./$(BIN_DIR)/$(BINARY_NAME)); \
	if echo "$$INIT_RESP" | grep -q '"name":"hba-monitor"'; then \
		echo "  ✓ Handshake (m3tal.init): SUCCESS"; \
	else \
		echo "  ✗ Handshake (m3tal.init): FAILED ($$INIT_RESP)"; exit 1; \
	fi
	@echo "📊 Testing telemetry collection..."
	@COLLECT_RESP=$$(echo '{"jsonrpc":"2.0","id":2,"method":"m3tal.collect"}' | ./$(BIN_DIR)/$(BINARY_NAME)); \
	if echo "$$COLLECT_RESP" | grep -q '"status":"ok"'; then \
		echo "  ✓ Collector (m3tal.collect): SUCCESS"; \
	else \
		echo "  ✗ Collector (m3tal.collect): FAILED ($$COLLECT_RESP)"; exit 1; \
	fi
	@echo "🛑 Testing graceful shutdown..."
	@SHUTDOWN_RESP=$$(echo '{"jsonrpc":"2.0","id":5,"method":"m3tal.shutdown"}' | ./$(BIN_DIR)/$(BINARY_NAME)); \
	if echo "$$SHUTDOWN_RESP" | grep -q '"status":"ok"'; then \
		echo "  ✓ Shutdown (m3tal.shutdown): SUCCESS"; \
	else \
		echo "  ✗ Shutdown (m3tal.shutdown): FAILED ($$SHUTDOWN_RESP)"; exit 1; \
	fi
	@echo "✅ All IPC tests passed!"

test-ui:
	@echo "🖥️ Running Playwright UI verification..."
	@PW_PATH="$${NODE_PATH:-$$HOME/.local/lib/node_modules/@playwright/test/node_modules}"; \
	NODE_PATH="$$PW_PATH" node tests/ui_verify.js

audit:
	@../scripts/audit-plugin.sh . --strict

clean:
	@rm -rf $(BIN_DIR)
