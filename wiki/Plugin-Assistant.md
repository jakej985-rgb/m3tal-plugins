# Local AI Assistant (`m3tal-assistant`)

- **Status**: `developing` *(package not yet published to APT)*
- **Directory**: `m3tal-assistant/`
- **Process Name**: `m3tal-assistant`
- **Debian Package**: `m3tal-plugin-assistant` *(unpublished)*
- **Release Unit**: `assistant`
- **UI Route**: `/assistant` (`local_assistant` tab)
- **Capabilities**: `collector`, `actions`, `ui_view`, `settings`

## Overview

Local documentation RAG engine, Ollama/local model integration, and safe Core mutation planner. This directory replaces the former `m3tal-ai` prototype.

Answers questions from local M3TAL documentation, queries Core read-only endpoints when configured, and proposes schema-constrained, allowlisted Core actions that require individual user confirmation. Model output is never executed as a command on its own.

## Relationship to `m3tal-llm`

- `m3tal-llm` is the experimental model/training/serving repository.
- `m3tal-assistant` is the assistant/plugin-side integration point.

## Settings

- `llm_url` — base URL for the local LLM inference server (default `http://127.0.0.1:8080`).
- `api_url` — base URL for M3TAL Core read-only endpoints (default `http://localhost:5050`).
