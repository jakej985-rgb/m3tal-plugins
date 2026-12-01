# Local AI Assistant (`m3tal-assistant`)

- **Status**: `developing`
- **Directory**: `m3tal-assistant/`
- **Process Name**: `m3tal-assistant`
- **Debian Package**: `m3tal-plugin-assistant`
- **Release Unit**: `assistant`
- **UI Route**: `/assistant` (`Assistant` tab, `local_assistant`)
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`

## Overview

Local documentation RAG engine, Ollama/local model integration, and safe Core mutation planner. Replaces the earlier `m3tal-ai` prototype directory.

## Ecosystem Relationship

- **`m3tal-llm`**: Research, training, and serving repository.
- **`m3tal-assistant`**: Assistant/plugin-side consumer (model proposals remain schema-constrained, allowlisted, and individually confirmed).

## Development Commands

```bash
make build PLUGIN=m3tal-assistant
make test PLUGIN=m3tal-assistant
make audit PLUGIN=m3tal-assistant
```
