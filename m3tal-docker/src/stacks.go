package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// StackTemplate represents a verified, production-ready compose template.
type StackTemplate struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Category    string   `json:"category"`
	Description string   `json:"description"`
	Icon        string   `json:"icon"`
	YAMLContent string   `json:"yaml_content"`
	Variables   []string `json:"variables"`
	Ports       []string `json:"ports"`
	Volumes     []string `json:"volumes"`
}

var (
	templatesMu      sync.RWMutex
	curatedTemplates = []StackTemplate{
		{
			ID:          "home-assistant",
			Title:       "Home Assistant",
			Category:    "Home Automation",
			Description: "Open source home automation that puts local control and privacy first.",
			Icon:        "home",
			Ports:       []string{"8123:8123"},
			Volumes:     []string{"/etc/localtime:ro", "./config:/config"},
			Variables:   []string{"TZ=America/Denver"},
			YAMLContent: `services:
  homeassistant:
    container_name: homeassistant
    image: "ghcr.io/home-assistant/home-assistant:stable"
    volumes:
      - ./config:/config
      - /etc/localtime:/etc/localtime:ro
    restart: unless-stopped
    privileged: true
    network_mode: host
`,
		},
		{
			ID:          "plex",
			Title:       "Plex Media Server",
			Category:    "Media & Streaming",
			Description: "Organizes video, audio, and photos from a user's collection and streams them to players.",
			Icon:        "play-circle",
			Ports:       []string{"32400:32400/tcp"},
			Volumes:     []string{"./config:/config", "./tv:/tv", "./movies:/movies"},
			Variables:   []string{"PLEX_CLAIM=", "TZ=America/Denver"},
			YAMLContent: `services:
  plex:
    image: lscr.io/linuxserver/plex:latest
    container_name: plex
    network_mode: host
    environment:
      - PUID=1000
      - PGID=1000
      - TZ=America/Denver
      - VERSION=docker
      - PLEX_CLAIM=
    volumes:
      - ./config:/config
      - ./tv:/tv
      - ./movies:/movies
    restart: unless-stopped
`,
		},
		{
			ID:          "nextcloud",
			Title:       "Nextcloud AIO",
			Category:    "Productivity & Cloud",
			Description: "Self-hosted productivity platform keeping you in control of your data.",
			Icon:        "cloud",
			Ports:       []string{"80:80", "8080:8080", "8443:8443"},
			Volumes:     []string{"nextcloud_aio_mastercontainer:/mnt/docker-aio-config", "/var/run/docker.sock:/var/run/docker.sock:ro"},
			Variables:   []string{"NEXTCLOUD_DATADIR=/mnt/ncdata"},
			YAMLContent: `services:
  nextcloud-aio-mastercontainer:
    image: nextcloud/all-in-one:latest
    init: true
    container_name: nextcloud-aio-mastercontainer
    restart: always
    ports:
      - "80:80"
      - "8080:8080"
      - "8443:8443"
    environment:
      - APACHE_PORT=11000
      - APACHE_IP_BINDING=0.0.0.0
    volumes:
      - nextcloud_aio_mastercontainer:/mnt/docker-aio-config
      - /var/run/docker.sock:/var/run/docker.sock:ro
volumes:
  nextcloud_aio_mastercontainer:
    name: nextcloud_aio_mastercontainer
`,
		},
		{
			ID:          "ollama-webui",
			Title:       "Ollama + Open WebUI",
			Category:    "Local AI & LLM",
			Description: "Local LLM inference runner with ChatGPT-like web interface and model manager.",
			Icon:        "cpu",
			Ports:       []string{"3000:8080", "11434:11434"},
			Volumes:     []string{"ollama:/root/.ollama", "open-webui:/app/backend/data"},
			Variables:   []string{"OLLAMA_BASE_URL=http://ollama:11434"},
			YAMLContent: `services:
  ollama:
    image: ollama/ollama:latest
    container_name: ollama
    restart: unless-stopped
    ports:
      - "11434:11434"
    volumes:
      - ollama:/root/.ollama

  open-webui:
    image: ghcr.io/open-webui/open-webui:main
    container_name: open-webui
    restart: unless-stopped
    ports:
      - "3000:8080"
    environment:
      - OLLAMA_BASE_URL=http://ollama:11434
    volumes:
      - open-webui:/app/backend/data
    depends_on:
      - ollama

volumes:
  ollama:
  open-webui:
`,
		},
		{
			ID:          "monitoring",
			Title:       "Prometheus + Grafana",
			Category:    "Monitoring & Metrics",
			Description: "Industry standard time-series database with visual analytics dashboards.",
			Icon:        "activity",
			Ports:       []string{"9090:9090", "3000:3000"},
			Volumes:     []string{"prometheus_data:/prometheus", "grafana_data:/var/lib/grafana"},
			Variables:   []string{"GF_SECURITY_ADMIN_PASSWORD=admin"},
			YAMLContent: `services:
  prometheus:
    image: prom/prometheus:latest
    container_name: prometheus
    restart: unless-stopped
    ports:
      - "9090:9090"
    volumes:
      - prometheus_data:/prometheus

  grafana:
    image: grafana/grafana:latest
    container_name: grafana
    restart: unless-stopped
    ports:
      - "3000:3000"
    volumes:
      - grafana_data:/var/lib/grafana
    depends_on:
      - prometheus

volumes:
  prometheus_data:
  grafana_data:
`,
		},
		{
			ID:          "traefik",
			Title:       "Traefik Proxy",
			Category:    "Networking & Proxy",
			Description: "Leading cloud-native edge router and reverse proxy with auto Let's Encrypt TLS.",
			Icon:        "globe",
			// The dashboard/API is unauthenticated, so its port is published on the
			// loopback interface only.
			Ports:     []string{"80:80", "443:443", "127.0.0.1:8080:8080"},
			Volumes:   []string{"/var/run/docker.sock:/var/run/docker.sock:ro", "./traefik.yaml:/traefik.yaml"},
			Variables: []string{"CF_API_EMAIL=", "CF_DNS_API_TOKEN="},
			YAMLContent: `services:
  traefik:
    image: traefik:v3.0
    container_name: traefik
    restart: unless-stopped
    command:
      - "--api.insecure=true"
      - "--providers.docker=true"
      - "--providers.docker.exposedbydefault=false"
      - "--entrypoints.web.address=:80"
      - "--entrypoints.websecure.address=:443"
    ports:
      - "80:80"
      - "443:443"
      # The dashboard/API has no authentication, so keep port 8080 on the host
      # loopback interface instead of publishing it on every interface.
      - "127.0.0.1:8080:8080"
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro
`,
		},
		{
			ID:          "uptime-kuma",
			Title:       "Uptime Kuma",
			Category:    "Monitoring & Status",
			Description: "Fancy self-hosted monitoring tool with beautiful public status pages.",
			Icon:        "check-circle",
			Ports:       []string{"3001:3001"},
			Volumes:     []string{"uptime-kuma:/app/data"},
			Variables:   []string{},
			YAMLContent: `services:
  uptime-kuma:
    image: louislam/uptime-kuma:latest
    container_name: uptime-kuma
    restart: unless-stopped
    ports:
      - "3001:3001"
    volumes:
      - uptime-kuma:/app/data
volumes:
  uptime-kuma:
`,
		},
	}
)

// ListTemplates returns all available curated compose templates.
func ListTemplates() []StackTemplate {
	templatesMu.RLock()
	defer templatesMu.RUnlock()
	res := make([]StackTemplate, len(curatedTemplates))
	copy(res, curatedTemplates)
	return res
}

// GetTemplate fetches a template by ID.
func GetTemplate(id string) (*StackTemplate, error) {
	templatesMu.RLock()
	defer templatesMu.RUnlock()
	for _, t := range curatedTemplates {
		if t.ID == id {
			return &t, nil
		}
	}
	return nil, fmt.Errorf("template not found: %s", id)
}

// LaunchTemplate writes a template into a new stack folder and returns its file path.
func LaunchTemplate(templateID, stackName string) (string, error) {
	tmpl, err := GetTemplate(templateID)
	if err != nil {
		return "", err
	}

	name := strings.TrimSpace(stackName)
	if name == "" {
		name = tmpl.ID
	}
	name = strings.ToLower(strings.ReplaceAll(name, " ", "-"))
	if !validStackName(name) {
		return "", fmt.Errorf("invalid stack name %q: must be a simple directory name without path separators or traversal", stackName)
	}

	baseDir := resolvedComposeRoot()
	targetDir := filepath.Join(baseDir, name)
	if !pathWithin(baseDir, targetDir) {
		return "", fmt.Errorf("stack destination %q escapes compose directory", targetDir)
	}
	composeFile := filepath.Join(targetDir, "compose.yaml")
	if _, err := os.Lstat(composeFile); err == nil {
		return "", fmt.Errorf("stack %q already exists at %s", name, composeFile)
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("check existing stack %s: %w", composeFile, err)
	}

	if err := os.MkdirAll(targetDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create stack directory: %w", err)
	}
	resolvedTarget := canonicalPath(targetDir)
	if !pathWithin(baseDir, resolvedTarget) {
		return "", fmt.Errorf("resolved stack directory %q escapes compose directory", resolvedTarget)
	}
	composeFile = filepath.Join(resolvedTarget, "compose.yaml")
	if _, err := os.Lstat(composeFile); err == nil {
		return "", fmt.Errorf("stack %q already exists at %s", name, composeFile)
	}

	if err := atomicWriteFile(composeFile, []byte(tmpl.YAMLContent), 0644); err != nil {
		return "", fmt.Errorf("failed to write compose.yaml: %w", err)
	}
	return composeFile, nil
}
