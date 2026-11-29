package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestJSONRPCServerLifecycle(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"m3tal.init"}`,
		`{"jsonrpc":"2.0","id":2,"method":"m3tal.collect"}`,
		`{"jsonrpc":"2.0","id":3,"method":"m3tal.action","params":{"action_id":"test_action"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"m3tal.shutdown"}`,
	}, "\n") + "\n"

	reader := strings.NewReader(input)
	var writer bytes.Buffer

	runServer(reader, &writer)

	lines := strings.Split(strings.TrimSpace(writer.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 responses, got %d: %v", len(lines), lines)
	}

	for i, line := range lines {
		var resp RPCResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("line %d: invalid JSON: %v", i, err)
		}
		if resp.Error != nil {
			t.Fatalf("line %d: unexpected error %v", i, resp.Error)
		}
	}
}
