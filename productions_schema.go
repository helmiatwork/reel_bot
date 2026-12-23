package main

import (
	"context"

	"github.com/jackc/pgx/v5"
)

func initProductions(ctx context.Context, l *Library) error {
	for _, s := range []string{
		`CREATE TABLE IF NOT EXISTS voice_presets (
			id BIGSERIAL PRIMARY KEY,
			name TEXT NOT NULL UNIQUE,
			language TEXT NOT NULL DEFAULT '',
			gender TEXT NOT NULL DEFAULT '',
			engine TEXT NOT NULL DEFAULT '',
			voice_id TEXT NOT NULL DEFAULT '',
			speed DOUBLE PRECISION NOT NULL DEFAULT 1,
			notes TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE IF NOT EXISTS video_styles (
			id BIGSERIAL PRIMARY KEY,
			name TEXT NOT NULL UNIQUE,
			description TEXT NOT NULL DEFAULT '',
			aspect TEXT NOT NULL DEFAULT '',
			seconds INT NOT NULL DEFAULT 0,
			engine_skill TEXT NOT NULL DEFAULT '',
			caption_rules TEXT NOT NULL DEFAULT '',
			default_voice_id BIGINT REFERENCES voice_presets(id))`,
		`CREATE TABLE IF NOT EXISTS productions (
			id BIGSERIAL PRIMARY KEY,
			title TEXT NOT NULL,
			idea TEXT NOT NULL DEFAULT '',
			style_id BIGINT REFERENCES video_styles(id),
			voice_id BIGINT REFERENCES voice_presets(id),
			status TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','review','approved','rendering','rendered','failed')),
			project_dir TEXT NOT NULL DEFAULT '',
			output_path TEXT NOT NULL DEFAULT '',
			notes TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			archived_at TIMESTAMPTZ)`,
		`CREATE TABLE IF NOT EXISTS production_beats (
			id BIGSERIAL PRIMARY KEY,
			production_id BIGINT NOT NULL REFERENCES productions(id) ON DELETE CASCADE,
			position INT NOT NULL,
			narration TEXT NOT NULL DEFAULT '',
			visual TEXT NOT NULL DEFAULT '',
			seconds DOUBLE PRECISION NOT NULL DEFAULT 0,
			sfx TEXT NOT NULL DEFAULT '')`,
		`CREATE TABLE IF NOT EXISTS render_jobs (
			id BIGSERIAL PRIMARY KEY,
			production_id BIGINT NOT NULL REFERENCES productions(id),
			status TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','done','failed')),
			error TEXT NOT NULL DEFAULT '',
			output_path TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			started_at TIMESTAMPTZ,
			finished_at TIMESTAMPTZ)`,
		"CREATE INDEX IF NOT EXISTS production_beats_production ON production_beats (production_id, position)",
		`INSERT INTO voice_presets (name, language, gender, engine, voice_id, notes) VALUES
			('Narrator Male (Ryan)', 'en', 'male', 'voicebox', 'Ryan', ''),
			('Narrator', 'en', 'female', 'voicebox', 'af_heart', 'kokoro')
			ON CONFLICT (name) DO NOTHING`,
	} {
		if _, err := l.pool.Exec(ctx, s); err != nil {
			return err
		}
	}
	return migrateRenderQueue(ctx, l)
}

// migrateRenderQueue adds what rendering in parts needs, to a new or an existing database. It is one
// transaction, so the new index being there means all of it is, and later starts take no table lock.
// The advisory lock keeps `serve` and `mcp` starting together from migrating at once.
func migrateRenderQueue(ctx context.Context, l *Library) error {
	return pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", renderLockKey+1); err != nil {
			return err
		}
		var done bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname = current_schema()
			AND indexname = 'render_jobs_active' AND indexdef LIKE '%kind%')`).Scan(&done); err != nil || done {
			return err
		}
		// productions before render_jobs: the order every other transaction locks them in
		for _, s := range []string{
			`ALTER TABLE productions ADD COLUMN IF NOT EXISTS part_count INT NOT NULL DEFAULT 0 CHECK (part_count BETWEEN 0 AND 100)`,
			`ALTER TABLE render_jobs
				ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT 'full' CHECK (kind IN ('full','part','merge')),
				ADD COLUMN IF NOT EXISTS part INT NOT NULL DEFAULT 0,
				ADD COLUMN IF NOT EXISTS batch_id BIGINT,
				ADD COLUMN IF NOT EXISTS priority INT NOT NULL DEFAULT 0,
				ADD COLUMN IF NOT EXISTS cancel_requested BOOLEAN NOT NULL DEFAULT false,
				DROP CONSTRAINT IF EXISTS render_jobs_status_check,
				ADD CONSTRAINT render_jobs_status_check CHECK (status IN ('queued','running','done','failed','cancelled'))`,
			"DROP INDEX IF EXISTS render_jobs_active",
			"CREATE UNIQUE INDEX render_jobs_active ON render_jobs (production_id, kind, part) WHERE status IN ('queued','running')",
		} {
			if _, err := tx.Exec(ctx, s); err != nil {
				return err
			}
		}
		return nil
	})
}
