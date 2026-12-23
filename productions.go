package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// A production is a code-made video in pre-production: idea, voice, style and beats. Agents write
// it, the user approves it over HTTP (never over MCP), then the render worker (render.go) builds it.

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
		"CREATE UNIQUE INDEX IF NOT EXISTS render_jobs_active ON render_jobs (production_id) WHERE status IN ('queued','running')",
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
	return nil
}

type VoicePreset struct {
	ID       int64   `json:"id,omitempty"`
	Name     string  `json:"name"`
	Language string  `json:"language,omitempty"`
	Gender   string  `json:"gender,omitempty"`
	Engine   string  `json:"engine,omitempty"`
	VoiceID  string  `json:"voice_id,omitempty" jsonschema:"the engine's own voice name"`
	Speed    float64 `json:"speed,omitempty" jsonschema:"0.25 to 4, default 1"`
	Notes    string  `json:"notes,omitempty"`
}

type VideoStyle struct {
	ID             int64  `json:"id,omitempty"`
	Name           string `json:"name"`
	Description    string `json:"description,omitempty"`
	Aspect         string `json:"aspect,omitempty" jsonschema:"e.g. 9:16"`
	Seconds        int    `json:"seconds,omitempty" jsonschema:"target length"`
	EngineSkill    string `json:"engine_skill,omitempty" jsonschema:"skill that renders this style"`
	CaptionRules   string `json:"caption_rules,omitempty"`
	DefaultVoiceID *int64 `json:"default_voice_id,omitempty"`
}

type Beat struct {
	Position  int     `json:"position,omitempty" jsonschema:"ignored on input: the list order is used"`
	Narration string  `json:"narration,omitempty"`
	Visual    string  `json:"visual,omitempty"`
	Seconds   float64 `json:"seconds,omitempty"`
	Sfx       string  `json:"sfx,omitempty"`
}

type Production struct {
	ID         int64     `json:"id"`
	Title      string    `json:"title"`
	Idea       string    `json:"idea"`
	StyleID    *int64    `json:"style_id"`
	VoiceID    *int64    `json:"voice_id"`
	Status     string    `json:"status"`
	ProjectDir string    `json:"project_dir"`
	OutputPath string    `json:"output_path"`
	Notes      string    `json:"notes"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
	Archived   bool      `json:"archived"`
}

// ProductionDetail is everything a render needs: Voice is the production's own or the style's default.
type ProductionDetail struct {
	Production
	Style *VideoStyle  `json:"style,omitempty"`
	Voice *VoicePreset `json:"voice,omitempty"`
	Beats []Beat       `json:"beats"`
}

// ProductionUpdate is the input of both add and update; nil fields are left alone.
type ProductionUpdate struct {
	Title      *string `json:"title,omitempty"`
	Idea       *string `json:"idea,omitempty"`
	StyleID    *int64  `json:"style_id,omitempty" jsonschema:"video style id; 0 clears"`
	VoiceID    *int64  `json:"voice_id,omitempty" jsonschema:"voice preset id; 0 uses the style's default"`
	Status     *string `json:"status,omitempty" jsonschema:"draft or review only; the user approves in the dashboard"`
	ProjectDir *string `json:"project_dir,omitempty" jsonschema:"one folder name under PRODUCTIONS_DIR holding full.sh"`
	Notes      *string `json:"notes,omitempty"`
	Beats      *[]Beat `json:"beats,omitempty" jsonschema:"replaces the whole beat list"`
	Archived   *bool   `json:"archived,omitempty" jsonschema:"true archives, false restores"`
}

const (
	voiceCols = "id, name, language, gender, engine, voice_id, speed, notes"
	styleCols = "id, name, description, aspect, seconds, engine_skill, caption_rules, default_voice_id"
	prodCols  = "id, title, idea, style_id, voice_id, status, project_dir, output_path, notes, created_at, updated_at, (archived_at IS NOT NULL)"

	maxShort = 300
	maxLong  = 20000
	maxBeats = 500
)

var projectDirRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

func checkText(name, s string, max int) error {
	if len(s) > max || strings.ContainsRune(s, 0) {
		return bad("%s is too long (max %d) or contains a NUL byte", name, max)
	}
	return nil
}

func checkSeconds(s float64) error {
	if !(s >= 0 && s <= 36000) { // also rejects NaN
		return bad("seconds must be between 0 and 36000")
	}
	return nil
}

// dbError turns constraint violations the caller can cause into messages.
func dbError(err error, what string) error {
	var pe *pgconn.PgError
	if errors.As(err, &pe) {
		switch pe.Code {
		case "23505":
			return bad("%s already exists", what)
		case "23503":
			return bad("%s refers to a voice or style that does not exist", what)
		}
	}
	return err
}

func (l *Library) AddVoicePreset(ctx context.Context, v VoicePreset) (VoicePreset, error) {
	v.Name = strings.TrimSpace(v.Name)
	if v.Speed == 0 {
		v.Speed = 1
	}
	if v.Name == "" || !(v.Speed >= 0.25 && v.Speed <= 4) {
		return v, bad("name is required and speed must be between 0.25 and 4")
	}
	for _, s := range []string{v.Name, v.Language, v.Gender, v.Engine, v.VoiceID} {
		if err := checkText("field", s, maxShort); err != nil {
			return v, err
		}
	}
	if err := checkText("notes", v.Notes, maxLong); err != nil {
		return v, err
	}
	err := l.pool.QueryRow(ctx, `INSERT INTO voice_presets (name, language, gender, engine, voice_id, speed, notes)
		VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`, v.Name, v.Language, v.Gender, v.Engine, v.VoiceID, v.Speed, v.Notes).Scan(&v.ID)
	return v, dbError(err, "voice preset")
}

func (l *Library) AddVideoStyle(ctx context.Context, s VideoStyle) (VideoStyle, error) {
	s.Name = strings.TrimSpace(s.Name)
	if s.DefaultVoiceID != nil && *s.DefaultVoiceID == 0 {
		s.DefaultVoiceID = nil
	}
	if s.Name == "" || s.Seconds < 0 || s.Seconds > 36000 {
		return s, bad("name is required and seconds must be between 0 and 36000")
	}
	for _, v := range []string{s.Name, s.Aspect, s.EngineSkill} {
		if err := checkText("field", v, maxShort); err != nil {
			return s, err
		}
	}
	for _, v := range []string{s.Description, s.CaptionRules} {
		if err := checkText("description or caption_rules", v, maxLong); err != nil {
			return s, err
		}
	}
	err := l.pool.QueryRow(ctx, `INSERT INTO video_styles (name, description, aspect, seconds, engine_skill, caption_rules, default_voice_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`, s.Name, s.Description, s.Aspect, s.Seconds, s.EngineSkill, s.CaptionRules, s.DefaultVoiceID).Scan(&s.ID)
	return s, dbError(err, "video style")
}

// collect runs a query whose columns are in T's field order.
func collect[T any](ctx context.Context, l *Library, sql string, args ...any) ([]T, error) {
	rows, err := l.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[T])
}

func (l *Library) ListVoicePresets(ctx context.Context) ([]VoicePreset, error) {
	return collect[VoicePreset](ctx, l, "SELECT "+voiceCols+" FROM voice_presets ORDER BY id LIMIT 200")
}

func (l *Library) ListVideoStyles(ctx context.Context) ([]VideoStyle, error) {
	return collect[VideoStyle](ctx, l, "SELECT "+styleCols+" FROM video_styles ORDER BY id LIMIT 200")
}

// draft is the writable part of a production row; 0 ids mean NULL.
type draft struct {
	title, idea, status, dir, notes string
	style, voice                    int64
	archived                        bool
}

// apply validates in and overlays it on d. Changing what gets rendered drops an earlier approval.
func (d *draft) apply(in ProductionUpdate) error {
	before := *d
	for _, f := range []struct {
		name string
		src  *string
		dst  *string
		max  int
	}{{"title", in.Title, &d.title, maxShort}, {"idea", in.Idea, &d.idea, maxLong}, {"notes", in.Notes, &d.notes, maxLong}, {"project_dir", in.ProjectDir, &d.dir, 200}} {
		if f.src == nil {
			continue
		}
		if err := checkText(f.name, *f.src, f.max); err != nil {
			return err
		}
		*f.dst = *f.src
	}
	if d.title = strings.TrimSpace(d.title); d.title == "" {
		return bad("title is required")
	}
	if d.dir != "" && !projectDirRe.MatchString(d.dir) {
		return bad("project_dir must be one folder name: letters, digits, '.', '_' or '-', starting with a letter or digit")
	}
	if in.StyleID != nil {
		d.style = *in.StyleID
	}
	if in.VoiceID != nil {
		d.voice = *in.VoiceID
	}
	if in.Archived != nil {
		d.archived = *in.Archived
	}
	if in.Beats != nil {
		if len(*in.Beats) > maxBeats {
			return bad("at most %d beats", maxBeats)
		}
		for _, b := range *in.Beats {
			if err := errors.Join(checkText("narration", b.Narration, maxLong), checkText("visual", b.Visual, maxLong),
				checkText("sfx", b.Sfx, maxShort), checkSeconds(b.Seconds)); err != nil {
				return bad("beat: %v", err)
			}
		}
	}
	if in.Status != nil {
		if *in.Status != "draft" && *in.Status != "review" {
			return bad("status can only be set to draft or review; approval is done by the user, rendering by the worker")
		}
		d.status = *in.Status
	} else if (in.Beats != nil || d.dir != before.dir || d.voice != before.voice || d.style != before.style) &&
		(d.status == "approved" || d.status == "rendered" || d.status == "failed") {
		d.status = "draft"
	}
	return nil
}

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

func writeProductionBeats(ctx context.Context, tx pgx.Tx, id int64, beats []Beat) error {
	if _, err := tx.Exec(ctx, "DELETE FROM production_beats WHERE production_id = $1", id); err != nil {
		return err
	}
	for i, b := range beats {
		if _, err := tx.Exec(ctx, "INSERT INTO production_beats (production_id, position, narration, visual, seconds, sfx) VALUES ($1,$2,$3,$4,$5,$6)",
			id, i, b.Narration, b.Visual, b.Seconds, b.Sfx); err != nil {
			return err
		}
	}
	return nil
}

func (l *Library) AddProduction(ctx context.Context, in ProductionUpdate) (ProductionDetail, error) {
	d := draft{status: "draft"}
	if err := d.apply(in); err != nil {
		return ProductionDetail{}, err
	}
	var id int64
	err := pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO productions (title, idea, style_id, voice_id, status, project_dir, notes)
			VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`, d.title, d.idea, nullID(d.style), nullID(d.voice), d.status, d.dir, d.notes).Scan(&id); err != nil {
			return dbError(err, "production")
		}
		if in.Beats == nil {
			return nil
		}
		return writeProductionBeats(ctx, tx, id, *in.Beats)
	})
	if err != nil {
		return ProductionDetail{}, err
	}
	return l.GetProduction(ctx, id)
}

var errProductionNotFound = &UserError{Msg: "production not found", NotFound: true}

// withLocked runs fn holding the production's row lock, so a status check and the write that
// depends on it cannot be split by another request. It refuses while a render is queued or running.
func (l *Library) withLocked(ctx context.Context, id int64, fn func(pgx.Tx, draft) error) error {
	return pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		var d draft
		err := tx.QueryRow(ctx, `SELECT title, idea, status, project_dir, notes, COALESCE(style_id, 0), COALESCE(voice_id, 0), archived_at IS NOT NULL
			FROM productions WHERE id = $1 FOR UPDATE`, id).Scan(&d.title, &d.idea, &d.status, &d.dir, &d.notes, &d.style, &d.voice, &d.archived)
		if errors.Is(err, pgx.ErrNoRows) {
			return errProductionNotFound
		}
		if err != nil {
			return err
		}
		var active bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM render_jobs WHERE production_id = $1 AND status IN ('queued','running'))", id).Scan(&active); err != nil {
			return err
		}
		if active {
			return bad("a render of production %d is queued or running; wait for it to finish", id)
		}
		return fn(tx, d)
	})
}

func (l *Library) UpdateProduction(ctx context.Context, id int64, in ProductionUpdate) (ProductionDetail, error) {
	err := l.withLocked(ctx, id, func(tx pgx.Tx, d draft) error {
		if err := d.apply(in); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE productions SET title=$2, idea=$3, style_id=$4, voice_id=$5, status=$6, project_dir=$7, notes=$8,
			archived_at = CASE WHEN $9 THEN COALESCE(archived_at, now()) END, updated_at = clock_timestamp() WHERE id=$1`,
			id, d.title, d.idea, nullID(d.style), nullID(d.voice), d.status, d.dir, d.notes, d.archived); err != nil {
			return dbError(err, "production")
		}
		if in.Beats == nil {
			return nil
		}
		return writeProductionBeats(ctx, tx, id, *in.Beats)
	})
	if err != nil {
		return ProductionDetail{}, err
	}
	return l.GetProduction(ctx, id)
}

// ApproveProduction is the user's sign-off on the version they saw: viewed is its updated_at.
// It is reachable over HTTP only, never MCP.
func (l *Library) ApproveProduction(ctx context.Context, id int64, viewed time.Time) (ProductionDetail, error) {
	err := l.withLocked(ctx, id, func(tx pgx.Tx, d draft) error {
		if d.archived || (d.status != "draft" && d.status != "review" && d.status != "approved") {
			return bad("cannot approve: status is %s (archived: %v)", d.status, d.archived)
		}
		var current time.Time
		if err := tx.QueryRow(ctx, "SELECT updated_at FROM productions WHERE id = $1", id).Scan(&current); err != nil {
			return err
		}
		if !current.Equal(viewed) {
			return bad("the production changed since you viewed it: reload it, check it and approve again")
		}
		_, err := tx.Exec(ctx, "UPDATE productions SET status = 'approved', updated_at = clock_timestamp() WHERE id = $1", id)
		return err
	})
	if err != nil {
		return ProductionDetail{}, err
	}
	return l.GetProduction(ctx, id)
}

func (l *Library) ArchiveProduction(ctx context.Context, id int64) error {
	return l.withLocked(ctx, id, func(tx pgx.Tx, _ draft) error {
		_, err := tx.Exec(ctx, "UPDATE productions SET archived_at = COALESCE(archived_at, now()) WHERE id = $1", id)
		return err
	})
}

func (l *Library) GetProduction(ctx context.Context, id int64) (ProductionDetail, error) {
	var out ProductionDetail
	ps, err := collect[Production](ctx, l, "SELECT "+prodCols+" FROM productions WHERE id = $1", id)
	if err != nil {
		return out, err
	}
	if len(ps) == 0 {
		return out, errProductionNotFound
	}
	out.Production = ps[0]
	voice := out.VoiceID
	if out.StyleID != nil {
		ss, err := collect[VideoStyle](ctx, l, "SELECT "+styleCols+" FROM video_styles WHERE id = $1", *out.StyleID)
		if err != nil || len(ss) == 0 {
			return out, err
		}
		out.Style = &ss[0]
		if voice == nil {
			voice = ss[0].DefaultVoiceID
		}
	}
	if voice != nil {
		vs, err := collect[VoicePreset](ctx, l, "SELECT "+voiceCols+" FROM voice_presets WHERE id = $1", *voice)
		if err != nil || len(vs) == 0 {
			return out, err
		}
		out.Voice = &vs[0]
	}
	out.Beats, err = collect[Beat](ctx, l, "SELECT position, narration, visual, seconds, sfx FROM production_beats WHERE production_id = $1 ORDER BY position", id)
	return out, err
}

func page(limit, offset int) (int, int) {
	if limit < 1 || limit > 200 {
		limit = 50
	}
	return limit, max(offset, 0)
}

func (l *Library) ListProductions(ctx context.Context, query, status string, archived bool, limit, offset int) ([]Production, int, error) {
	where, args := "archived_at IS NULL", []any{}
	if archived {
		where = "archived_at IS NOT NULL"
	}
	if status != "" {
		switch status {
		case "draft", "review", "approved", "rendering", "rendered", "failed":
		default:
			return nil, 0, bad("status must be draft, review, approved, rendering, rendered or failed")
		}
		args = append(args, status)
		where += fmt.Sprintf(" AND status = $%d", len(args))
	}
	if q := strings.TrimSpace(query); q != "" {
		if err := checkText("q", q, maxShort); err != nil {
			return nil, 0, err
		}
		args = append(args, "%"+q+"%")
		where += fmt.Sprintf(" AND (title ILIKE $%d OR idea ILIKE $%d)", len(args), len(args))
	}
	var total int
	if err := l.pool.QueryRow(ctx, "SELECT count(*) FROM productions WHERE "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit, offset = page(limit, offset)
	args = append(args, limit, offset)
	items, err := collect[Production](ctx, l, fmt.Sprintf("SELECT %s FROM productions WHERE %s ORDER BY id DESC LIMIT $%d OFFSET $%d",
		prodCols, where, len(args)-1, len(args)), args...)
	return items, total, err
}
