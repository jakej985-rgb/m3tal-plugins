# Changelog

All notable changes to the `m3tal-assistant` plugin will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.0] - 2026-11-23

### Added
- Standard M3TAL JSON-RPC 2.0 stdio daemon mode (`m3tal.init`, `m3tal.collect`, `m3tal.action`, `m3tal.shutdown`).
- Process identity initialization matching `m3tal-assistant`.
- Local documentation indexing and RAG pipeline.
- Read-only M3TAL Core API integration and confirmation boundaries.
- Standard plugin manifest conforming to `m3tal.io/v1alpha1`.


## [0.2.0] - 2026-11-29

### 🚀 Changes & Improvements
- **feat: consolidate plugins and standardize manifests/agents** (`e3f31c6`)

---

## [0.2.3] - 2026-12-26

### 🚀 Changes & Improvements
- **fix(versions): compare hba-monitor init test to PluginVersion and sync assistant** (`af73e93`)

---

## [0.2.2] - 2026-12-01

### 🚀 Changes & Improvements
- **fix(plugins): harden settings loading and action decoding across daemons (#129)** (`8bfbcaf`)

---

## [0.2.1] - 2026-11-30

### 🚀 Changes & Improvements
- **fix(pr-81): assert the unknown-action response in the settings tests** (`9159801`)
- **fix(pr-81): keep the init contract and protect editor edits on template launch** (`5a7f5a7`)
- **fix(pr-81): make Compose/Templates usable, enforce settings and secure templates** (`74f9f86`)
- **fix(pr-81): resolve all 15 review blockers across workflow, docker, smart/bench/assistant UI, samba-nfs, and schemas** (`5f316ef`)

---

