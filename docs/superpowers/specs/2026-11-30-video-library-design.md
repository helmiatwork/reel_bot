# Reelbot as a data store and MCP service: design

Status: implemented on branch `chore/remove-skill-overlap-features`. Date: 2026-11-30.

## Intent

Reelbot stores data and serves it over MCP. The server calls no AI: `claude -p` and `antigravity -p` are retired. All AI work happens in an interactive Claude Code session, where the agent reads and writes Reelbot data through MCP tools on the user's instruction. Nothing runs on its own.

The first piece was a curated library of raw video, so an agent can find footage by what it shows. It grew into the pieces listed under Design.

## Direction (decided 2026-11-30)

Remove every earlier feature and rewrite the service in Go. The old code is the git tag `pre-library-rewrite`, so it can be reviewed or restored. Reelbot is now PostgreSQL, one Go binary (HTTP API, embedded Svelte dashboard, MCP server) and no login.

Git keeps code, not data. Rows of the old tables (`sources`, `video_analysis`, analytics, creators, cookies and so on) are not in git. The new code never drops an old table; it leaves them in place unused. A `pg_dump` of the old database was not taken, because macOS privacy rules (TCC) blocked the old postgres job.

## Goals

- Store raw media the user chose to keep, with descriptions an agent can search.
- Keep notes on what works (Learning) and formats of content (Content Types), with the source videos behind each format.
- Plan remakes of a source video with the story unchanged (Copy).
- Full CRUD for the agent through MCP, with the same data in the dashboard.
- No server-side AI call anywhere.

## Non-goals

Embedding or semantic search, background jobs, rendering or editing video inside Reelbot, migrating rows from the old tables.

## Anti-goals

Any media entering without the user's decision. A library that fills with every file the system produces.

## Constraints

- PostgreSQL only.
- Tables are created idempotently on start (`CREATE TABLE IF NOT EXISTS`, `ADD COLUMN IF NOT EXISTS`).
- Nothing is deleted. `DELETE` routes and `archive_*` tools set `archived_at`.
- No `claude_runner`, no headless agent.
- Claude 5.5 model names only, if a model name is ever needed.

## Design

| Piece | Tables | What it holds |
|---|---|---|
| Library | `media_assets` | video, audio and image files; `status` pending or approved; approval needs a description; full-text search; unique `sha256` rejects duplicates |
| Learning | `learnings` | notes with `source` social_media, competitor or content_type; plain-text summary; HTML description sanitized on every write; optional storyboard image (a library asset) |
| Actors | `actors`, `actor_media` | named people or characters, tags, reference images or videos (the first is the cover) |
| Content Types | `learnings` with source content_type | a format such as narrated video, with its rules and variants |
| Contents | `contents`, `content_beats` | one row per source video: about 60 attributes (source, technical, narration, structure, visual, audio, notes) plus a beat-by-beat breakdown; the normalized URL is unique, so a stored video is rejected with its id |
| Copy | `copies`, `copy_roles`, `copy_beats` | a plan to remake one content: roles are seeded from the source characters; you set one actor per role and a new background per beat; beats, timing and captions stay locked to the source |

`contents` columns are generated from one field registry in `contents.go`, so a new attribute is one line. The rarely used remainder goes into a JSONB `extra` column.

The server only stores. Measurable attributes (duration, resolution, loudness, silence) come from `ffprobe` and `ffmpeg` run by the agent. Judged attributes (hook type, flow type) are written by the agent, and an unknown attribute stays empty instead of being guessed.

Intake for the library: `POST /library/upload` and `POST /library/import` (a URL downloaded with `yt-dlp`) create a `pending` row. The agent uses `add_asset` for the same.

The interface is the HTTP API in `docs/NATIVE_SETUP.md`, the MCP tools listed there, and the dashboard pages Library, Learning (social media, competitor), Content Types, Copy and Actors.

## Decisions made during the build

- Approval through MCP is allowed: the user directs the agent in the CLI, which is the oversight.
- Competitor breakdowns do not belong in Learning, which is for teaching notes. They live in Contents under a Content Type, and a Copy points at a Content.
- One actor per role in a Copy, applied to every beat. Only backgrounds differ per beat.
- `url` and `channel_url` must be http(s), because the dashboard renders them as links.

## Left open

- The server starts by hand with `nohup`; a launchd job hung when it ran a freshly built binary, so it does not survive a reboot.
- The dashboard has no form to add or edit a Content; agents and the API fill it.
- Tiptap has no table extension, so never put `<table>` in a learning description.
