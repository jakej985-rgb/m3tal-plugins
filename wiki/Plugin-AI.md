# Local AI Assistant (`m3tal-ai`)

- **Status**: `developing` *(prototype — not yet an installable Core plugin)*
- **Directory**: `m3tal-ai/`
- **Process Name**: `m3tal-ai` *(prototype)*
- **Debian Package**: none yet

## Overview

Deterministic M3TAL assistant and RAG prototype under `cmd/m3tal-ai` and `internal/assistant`. It answers questions from local documentation, queries Core read-only, and proposes schema-constrained, allowlisted Core actions that require individual user confirmation.

## Ecosystem Relationship

- **`m3tal-llm`**: Research, training, and serving repository.
- **`m3tal-ai`**: Assistant/plugin-side consumer (optionally using a model via a `Generator` interface).

## Remaining Work for Plugin Release

- `plugin.yaml` manifest
- Plugin `Makefile` / build target
- UI bundle integration decision
- Release unit registration in `release-units.json`
