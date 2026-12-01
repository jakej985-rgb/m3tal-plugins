package main

import (
	"encoding/json"
	"io"
	"os"
	"testing"
)

// runActionCapture runs one action and returns its protocol response.
func runActionCapture(t *testing.T, params string) RPCResponse {
	t.Helper()
	oldStdout := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("create pipe: %v", err)
	}
	os.Stdout = writer
	handleAction(&RPCRequest{JSONRPC: "2.0", ID: 1, Params: json.RawMessage(params)})
	if err := writer.Close(); err != nil {
		t.Fatalf("close pipe writer: %v", err)
	}
	os.Stdout = oldStdout
	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read action response: %v", err)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("close action response reader: %v", err)
	}

	var response RPCResponse
	if err := json.Unmarshal(output, &response); err != nil {
		t.Fatalf("decode action response %q: %v", output, err)
	}
	return response
}

// TestActionRejectsUndecodableParameters covers a request whose typed params
// cannot be decoded: it must fail with -32602 instead of dispatching a partially
// decoded action.
func TestActionRejectsUndecodableParameters(t *testing.T) {
	response := runActionCapture(t, `{"action_id":"get_shares","target":123}`)
	if response.Error == nil || response.Error.Code != -32602 {
		t.Fatalf("undecodable action parameters did not return -32602: %#v", response)
	}
}
