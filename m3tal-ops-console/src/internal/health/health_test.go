package health

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/config"
	"github.com/jakej985-rgb/m3tal-plugins/m3tal-ops-console/internal/execution"
)

func TestHealthCollectorStatusAndSanitization(t *testing.T) {
	cfg := config.Default()
	router := execution.NewExecutionRouter()
	col := NewCollector(func() config.Config { return cfg }, router, nil, nil, nil, nil)

	rep := col.Collect(context.Background())
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.ToLower(string(raw)), "private_key") {
		t.Fatal("health report should never include private key fields")
	}
	if rep.DefaultBackend != "native" {
		t.Fatalf("expected native backend, got %q", rep.DefaultBackend)
	}
}
