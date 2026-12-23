# Reelbot

A curated media library (video, audio, image) written in Go, plus Learning notes, Actors and Content Types (a type owns many source-video rows in `contents` with every attribute and a beat breakdown). Served over HTTP and MCP. No AI runs server-side; the agent in the CLI session does CRUD through the MCP tools. Everything else (analysis, ATM, Python pipeline) was removed on 2026-11-30 and lives in git history (tag `pre-library-rewrite`).

Read [`docs/NATIVE_SETUP.md`](docs/NATIVE_SETUP.md) before operating it: services, build, config, MCP registration, the macOS TCC gotcha.

- Code: `main.go` (entry, `.env`), `library.go` (Postgres CRUD, yt-dlp, ffprobe), `learnings.go` (learnings; source content_type = a content type), `actors.go`, `copies.go` (remake plans: a copy keeps the source story locked; actors per role, backgrounds per beat), `contents.go` (source videos of a content type; fields come from one registry, so a new attribute is one line), `jobs.go` (Postgres job queue + worker goroutines: bulk and channel download, then transcript), `intel.go` (transcripts via yt-dlp captions or whisper, export txt/srt/json, emotion analysis saved by the agent through MCP `save_emotion_analysis`), `server.go` (HTTP), `mcp.go` (MCP tools), `dashboard-svelte/` (UI source), `analytics-dashboard/` (built UI, tracked and embedded: rebuild and commit it on every frontend change).
- Postgres only. No auth, no AI calls, no `claude -p`.
- Design: `docs/superpowers/specs/2026-11-30-video-library-design.md`.
