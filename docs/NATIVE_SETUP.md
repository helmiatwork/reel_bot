# Reelbot: native setup

Reelbot is a data store plus an MCP service for short-form video work. One Go binary serves the HTTP API, the dashboard and an MCP server, backed by PostgreSQL. It calls no AI. An agent in a Claude Code session fills the data through MCP, or you do it in the dashboard.

What it stores:

- **Library**: raw video, audio and image files, each with a description an agent can search.
- **Learning**: notes (title, plain-text summary, rich HTML description) from social media or competitors. A learning can carry a storyboard image from the library.
- **Content types**: formats such as narrated video, kept as learnings with source `content_type`. A type owns many source videos.
- **Contents**: one row per source video, with its attributes (source, technical, narration, structure, visual, audio, notes) and a beat-by-beat breakdown down to camera, transition and element positions. A URL that is already stored is rejected.
- **Actors**: named people or characters with tags and reference images or videos.
- **Copy**: a plan to remake a stored source video with the story unchanged. Beats, timing and captions stay locked to the source; you set one actor per role and a new background per beat.

## Services

| Service | Port | How it runs |
|---|---|---|
| postgres | 5432 | launchd `com.reelbot.postgres` (`scripts/launchd/`) |
| reelbot | 8000 | launchd `com.reelbot.pipeline-api` (runs `./reelbot serve`) |

If another process holds port 8000 (a Docker container, for example), set `REELBOT_ADDR` to a free port.

## Build and run

```bash
go build -o reelbot .              # embeds analytics-dashboard/ into the binary
./reelbot serve                    # http://127.0.0.1:8000 (override with REELBOT_ADDR)
./reelbot mcp                      # MCP server over stdio
```

After a frontend change, run `cd dashboard-svelte && npm ci && npx vite build`, commit the rebuilt `analytics-dashboard/`, then rebuild the Go binary. The binary embeds the bundle, so the order matters.

## Config (`.env` in the repo root, never committed)

- `DATABASE_URL`: `postgresql://admin:<password>@localhost:5432/content_automation`. Add `?sslmode=disable` if the server has no TLS.
- `LIBRARY_DIR`: optional, default `./library` (media files, gitignored).
- `yt-dlp` and `ffprobe` must be on `PATH`: `yt-dlp` for URL import, `ffprobe` for duration.
- `PRODUCTIONS_DIR`: folder holding one folder per production, each with an executable `full.sh`. Unset: renders are refused. Set it for both `serve` and `mcp` (both read `.env`).
- `RENDER_PATH`: optional, `:`-separated directories put in front of `PATH` for `full.sh` (launchd has a short `PATH`).

## Productions and rendering

A production is pre-production for a code-made video: idea, style, voice and beats. Status goes `draft` or `review`, then `approved` (by the user, `POST /productions/{id}/approve` only, never MCP), then `rendering`, then `rendered` or `failed`. Changing beats, `project_dir`, voice or style of an approved, rendered or failed production returns it to `draft`. No change is accepted while a render is queued or running.

The `serve` process renders one job at a time, even if two `serve` processes share the database. It runs `./full.sh render_<jobid>` inside `PRODUCTIONS_DIR/<project_dir>`; the script must write `render_<jobid>.mp4` there. It gets only `PATH`, `HOME` and `HF_HUB_OFFLINE=1`, is killed with its whole process group after 1 hour or when the server stops (the job then runs again at the next start), and on failure the last 4 KB of its output are kept in the job.

Approval covers the data in the database, not the files in the project folder: whoever can edit `full.sh` decides what runs. The API has no login, so any local process can call the approve route. If the server is killed with `SIGKILL` or crashes, its `full.sh` keeps running; the next server leaves the job queued until that script has ended. This uses a lock on `PRODUCTIONS_DIR/.render.lock` that the script inherits as file descriptor 3: do not reuse or close fd 3 in `full.sh`, and do not leave a daemon running from it outside its process group, or the queue waits for that too.

On start the binary creates its tables: `media_assets`, `learnings`, `actors` and `actor_media`, `contents` and `content_beats`, `copies`, `copy_roles` and `copy_beats`, `voice_presets`, `video_styles`, `productions`, `production_beats` and `render_jobs`. A v1 `video_assets` table is renamed automatically. Tables from earlier versions are left in place and unused.

Nothing is deleted. Every `DELETE` route and every `archive_*` tool sets `archived_at`; restore with `PATCH {"archived": false}`, and list archived rows with `archived=1`.

## HTTP API (no auth, localhost only)

Requests need a loopback `Host`, cross-site writes are blocked, and JSON bodies need `Content-Type: application/json`.

- **Library**: `GET /library?q=&status=&kind=&limit=&offset=` (returns `assets` and `total`), `GET /library/{id}`, `POST /library/upload` (multipart `file`, `title`; video, audio and image extensions only, no svg), `POST /library/import` (`{"url","title","kind"}`), `PATCH /library/{id}`, `DELETE /library/{id}`, `GET /library/{id}/file`.
- **Learning**: `GET /learnings?source=&q=&limit=&offset=` (`source` is `social_media`, `competitor` or `content_type`), `GET /learnings/{id}`, `POST /learnings` (`source,title,summary,description`), `PATCH /learnings/{id}` (also `storyboard_asset_id`, an image asset; `0` clears), `DELETE /learnings/{id}`. `description` is HTML, sanitized with bluemonday on every write; the dashboard editor is Tiptap.
- **Actors**: `GET /actors`, `GET /actors/{id}`, `POST /actors`, `PATCH /actors/{id}`, `DELETE /actors/{id}`.
- **Contents**: `GET /contents?content_type_id=&q=&limit=&offset=` (summaries), `GET /contents/{id}` (all attributes and beats), `POST /contents` (flat JSON: `content_type_id`, `title`, any attribute, optional `beats`), `PATCH /contents/{id}` (only the fields sent; `beats` replaces the list), `DELETE /contents/{id}`. Unknown fields and bad enum values are rejected. `url` and `channel_url` must be http(s).
- **Copies**: `GET /copies`, `GET /copies/{id}`, `POST /copies` (`content_id` or `url`, optional `title`), `PATCH /copies/{id}` (`status`, `roles` set by role name, `beats` set by position), `DELETE /copies/{id}`.
- **Productions**: `GET|POST /voice-presets`, `GET|POST /video-styles`, `GET /productions?q=&status=&limit=&offset=`, `POST /productions`, `GET /productions/{id}` (with style, voice, beats), `PATCH /productions/{id}` (`beats` replaces the list), `DELETE /productions/{id}`, `POST /productions/{id}/approve` (body `{"updated_at": "<as shown by GET>"}`; refused if the production changed since), `POST /productions/{id}/render`, `GET /renders`, `GET /productions/{id}/video`.

## MCP

Register it in Claude Code with `claude mcp add reelbot -- /Users/ichigo/Documents/repo/helmi/reelbot/reelbot mcp`. Open a new session to see new tools.

- Assets: `add_asset`, `list_assets`, `get_asset`, `update_asset`, `archive_asset`. An asset needs a description before `status=approved`.
- Learnings: `add_learning`, `list_learnings`, `get_learning`, `update_learning`, `archive_learning`.
- Actors: `add_actor`, `list_actors`, `get_actor`, `update_actor`, `archive_actor`.
- Contents: `add_content`, `list_contents`, `get_content`, `update_content`, `archive_content`. Call `list_contents` first to check that a video is not already stored.
- Copies: `add_copy`, `list_copies`, `get_copy`, `update_copy`, `archive_copy`.
- Productions: `list_voice_presets`, `add_voice_preset`, `list_video_styles`, `add_video_style`, `add_production`, `list_productions`, `get_production`, `update_production` (also `archived`), `enqueue_render`, `list_renders`. There is no approve tool.

## macOS TCC

The repo lives under `~/Documents`. If a launchd job logs `Operation not permitted` (for example `global/pg_filenode.map` from postgres), grant Full Disk Access to the binary named in the log (`reelbot`, `/opt/homebrew/opt/postgresql@18/bin/postgres`), then restart the job.
