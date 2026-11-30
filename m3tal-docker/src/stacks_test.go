package main

import (
	"strings"
	"testing"
)

// TestTraefikTemplateKeepsDashboardOnLoopback guards against advertising a
// template whose unauthenticated dashboard/API is published on every interface.
func TestTraefikTemplateKeepsDashboardOnLoopback(t *testing.T) {
	template, err := GetTemplate("traefik")
	if err != nil {
		t.Fatalf("GetTemplate(traefik) failed: %v", err)
	}

	for _, line := range strings.Split(template.YAMLContent, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == `- "8080:8080"` || trimmed == "- 8080:8080" {
			t.Fatalf("traefik template publishes the dashboard on all host interfaces:\n%s", template.YAMLContent)
		}
	}
	if !strings.Contains(template.YAMLContent, `127.0.0.1:8080:8080`) {
		t.Fatalf("traefik template does not bind the dashboard port to loopback:\n%s", template.YAMLContent)
	}
	if !strings.Contains(template.YAMLContent, `- "80:80"`) || !strings.Contains(template.YAMLContent, `- "443:443"`) {
		t.Fatalf("traefik template lost its web entrypoints:\n%s", template.YAMLContent)
	}

	for _, port := range template.Ports {
		if port == "8080:8080" {
			t.Fatalf("template metadata still advertises 8080:8080 as a public port: %v", template.Ports)
		}
	}
	found := false
	for _, port := range template.Ports {
		if port == "127.0.0.1:8080:8080" {
			found = true
		}
	}
	if !found {
		t.Fatalf("template metadata does not record the loopback dashboard port: %v", template.Ports)
	}
}
