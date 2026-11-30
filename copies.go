package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// A copy is a plan to remake one source video (a contents row) with the story kept 100% the same:
// same beats, timing and captions, but other actors (one per role) and other backgrounds (per beat).
// The story itself is read from the source content; a copy only stores what is swapped.

var copyStatuses = map[string]bool{"draft": true, "ready": true, "produced": true}

func initCopies(ctx context.Context, l *Library) error {
	for _, s := range []string{
		`CREATE TABLE IF NOT EXISTS copies (
			id BIGSERIAL PRIMARY KEY,
			content_id BIGINT NOT NULL REFERENCES contents(id),
			title TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','ready','produced')),
			notes TEXT NOT NULL DEFAULT '',
			output_asset_id BIGINT REFERENCES media_assets(id),
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			archived_at TIMESTAMPTZ)`,
		`CREATE TABLE IF NOT EXISTS copy_roles (
			id BIGSERIAL PRIMARY KEY,
			copy_id BIGINT NOT NULL REFERENCES copies(id) ON DELETE CASCADE,
			role TEXT NOT NULL,
			original TEXT NOT NULL DEFAULT '',
			actor_id BIGINT REFERENCES actors(id),
			notes TEXT NOT NULL DEFAULT '',
			UNIQUE (copy_id, role))`,
		// position matches content_beats.position of the source; no FK because the source beats are rewritten on update.
		`CREATE TABLE IF NOT EXISTS copy_beats (
			id BIGSERIAL PRIMARY KEY,
			copy_id BIGINT NOT NULL REFERENCES copies(id) ON DELETE CASCADE,
			position INT NOT NULL,
			background TEXT NOT NULL DEFAULT '',
			background_asset_id BIGINT REFERENCES media_assets(id),
			notes TEXT NOT NULL DEFAULT '',
			UNIQUE (copy_id, position))`,
		"CREATE INDEX IF NOT EXISTS copies_content ON copies (content_id)",
	} {
		if _, err := l.pool.Exec(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

type RoleIn struct {
	Role    string  `json:"role"`
	ActorID *int64  `json:"actor_id,omitempty" jsonschema:"existing actor id; 0 clears; omit to keep"`
	Notes   *string `json:"notes,omitempty"`
}

type CopyBeatIn struct {
	Position          int     `json:"position" jsonschema:"0-based beat position of the source video"`
	Background        *string `json:"background,omitempty" jsonschema:"the replacement background for this beat, in words"`
	BackgroundAssetID *int64  `json:"background_asset_id,omitempty" jsonschema:"image asset in the library; 0 clears"`
	Notes             *string `json:"notes,omitempty"`
}

type CopyUpdate struct {
	Title         *string      `json:"title,omitempty"`
	Status        *string      `json:"status,omitempty" jsonschema:"draft, ready or produced"`
	Notes         *string      `json:"notes,omitempty"`
	OutputAssetID *int64       `json:"output_asset_id,omitempty" jsonschema:"video asset of the finished copy; 0 clears"`
	Roles         []RoleIn     `json:"roles,omitempty" jsonschema:"set the actor of a role (matched by role name); new names are added"`
	Beats         []CopyBeatIn `json:"beats,omitempty" jsonschema:"set backgrounds per beat position"`
	Archived      *bool        `json:"archived,omitempty" jsonschema:"true archives, false restores"`
}

type CopyAdd struct {
	ContentID int64        `json:"content_id,omitempty" jsonschema:"id of the source content; give this or url"`
	URL       string       `json:"url,omitempty" jsonschema:"url of a stored source content"`
	Title     string       `json:"title,omitempty"`
	Notes     string       `json:"notes,omitempty"`
	Roles     []RoleIn     `json:"roles,omitempty"`
	Beats     []CopyBeatIn `json:"beats,omitempty"`
}

// splitRole turns "Mom (kucing oranye lalu kucing abu-abu)" into role "Mom" and original "kucing oranye lalu kucing abu-abu".
func splitRole(s string) (string, string) {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, " ("); i > 0 && strings.HasSuffix(s, ")") {
		return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+2 : len(s)-1])
	}
	return s, ""
}

func (l *Library) checkActor(ctx context.Context, id int64) error {
	var n int
	if err := l.pool.QueryRow(ctx, "SELECT count(*) FROM actors WHERE id = $1 AND archived_at IS NULL", id).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return bad("actor %d does not exist or is archived", id)
	}
	return nil
}

func (l *Library) checkAsset(ctx context.Context, id int64, kind string) error {
	var n int
	if err := l.pool.QueryRow(ctx, "SELECT count(*) FROM media_assets WHERE id = $1 AND kind = $2", id, kind).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return bad("asset %d must be an existing %s asset", id, kind)
	}
	return nil
}

func (l *Library) applyRoles(ctx context.Context, tx pgx.Tx, copyID int64, roles []RoleIn) error {
	for _, r := range roles {
		name := strings.TrimSpace(r.Role)
		if name == "" {
			return bad("role name is required")
		}
		var actor any
		setActor := r.ActorID != nil
		if setActor && *r.ActorID != 0 {
			if err := l.checkActor(ctx, *r.ActorID); err != nil {
				return err
			}
			actor = *r.ActorID
		}
		var id int64
		err := tx.QueryRow(ctx, "SELECT id FROM copy_roles WHERE copy_id = $1 AND role = $2", copyID, name).Scan(&id)
		if err == pgx.ErrNoRows {
			notes := ""
			if r.Notes != nil {
				notes = *r.Notes
			}
			if _, err := tx.Exec(ctx, "INSERT INTO copy_roles (copy_id, role, actor_id, notes) VALUES ($1,$2,$3,$4)", copyID, name, actor, notes); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if setActor {
			if _, err := tx.Exec(ctx, "UPDATE copy_roles SET actor_id = $1 WHERE id = $2", actor, id); err != nil {
				return err
			}
		}
		if r.Notes != nil {
			if _, err := tx.Exec(ctx, "UPDATE copy_roles SET notes = $1 WHERE id = $2", *r.Notes, id); err != nil {
				return err
			}
		}
	}
	return nil
}

func (l *Library) applyBeats(ctx context.Context, tx pgx.Tx, copyID int64, beats []CopyBeatIn) error {
	for _, b := range beats {
		var id int64
		if err := tx.QueryRow(ctx, "SELECT id FROM copy_beats WHERE copy_id = $1 AND position = $2", copyID, b.Position).Scan(&id); err != nil {
			if err == pgx.ErrNoRows {
				return bad("the source has no beat at position %d", b.Position)
			}
			return err
		}
		if b.Background != nil {
			if _, err := tx.Exec(ctx, "UPDATE copy_beats SET background = $1 WHERE id = $2", strings.TrimSpace(*b.Background), id); err != nil {
				return err
			}
		}
		if b.BackgroundAssetID != nil {
			var asset any
			if *b.BackgroundAssetID != 0 {
				if err := l.checkAsset(ctx, *b.BackgroundAssetID, "image"); err != nil {
					return err
				}
				asset = *b.BackgroundAssetID
			}
			if _, err := tx.Exec(ctx, "UPDATE copy_beats SET background_asset_id = $1 WHERE id = $2", asset, id); err != nil {
				return err
			}
		}
		if b.Notes != nil {
			if _, err := tx.Exec(ctx, "UPDATE copy_beats SET notes = $1 WHERE id = $2", *b.Notes, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// AddCopy starts a copy of a stored source video. Roles come from the source characters and one
// copy beat is made per source beat, so the story stays locked to the source.
func (l *Library) AddCopy(ctx context.Context, in CopyAdd) (map[string]any, error) {
	cid := in.ContentID
	if cid == 0 && strings.TrimSpace(in.URL) != "" {
		_, _, key := urlKey(in.URL)
		if err := l.pool.QueryRow(ctx, "SELECT id FROM contents WHERE url_key = $1", key).Scan(&cid); err != nil {
			if err == pgx.ErrNoRows {
				return nil, bad("that url is not stored as a content yet; analyze it and add_content first")
			}
			return nil, err
		}
	}
	if cid == 0 {
		return nil, bad("give content_id or url")
	}
	var srcTitle string
	var chars []string
	if err := l.pool.QueryRow(ctx, "SELECT title, COALESCE(characters, '{}') FROM contents WHERE id = $1 AND archived_at IS NULL", cid).Scan(&srcTitle, &chars); err != nil {
		if err == pgx.ErrNoRows {
			return nil, bad("content %d does not exist or is archived", cid)
		}
		return nil, err
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		title = "Copy: " + srcTitle
	}
	tx, err := l.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var id int64
	if err := tx.QueryRow(ctx, "INSERT INTO copies (content_id, title, notes) VALUES ($1,$2,$3) RETURNING id", cid, title, in.Notes).Scan(&id); err != nil {
		return nil, err
	}
	for _, c := range chars {
		role, orig := splitRole(c)
		if role == "" {
			continue
		}
		if _, err := tx.Exec(ctx, "INSERT INTO copy_roles (copy_id, role, original) VALUES ($1,$2,$3) ON CONFLICT DO NOTHING", id, role, orig); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(ctx, "INSERT INTO copy_beats (copy_id, position) SELECT $1, position FROM content_beats WHERE content_id = $2", id, cid); err != nil {
		return nil, err
	}
	if err := l.applyRoles(ctx, tx, id, in.Roles); err != nil {
		return nil, err
	}
	if err := l.applyBeats(ctx, tx, id, in.Beats); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return l.GetCopy(ctx, id)
}

const copyOne = `SELECT to_jsonb(c) || jsonb_build_object(
	'archived', c.archived_at IS NOT NULL,
	'source', (SELECT (to_jsonb(ct) - 'url_key') || jsonb_build_object('content_type_title', (SELECT title FROM learnings WHERE id = ct.content_type_id)) FROM contents ct WHERE ct.id = c.content_id),
	'roles', COALESCE((SELECT jsonb_agg(jsonb_build_object('role', r.role, 'original', r.original, 'actor_id', r.actor_id, 'actor_name', a.name, 'notes', r.notes) ORDER BY r.id)
		FROM copy_roles r LEFT JOIN actors a ON a.id = r.actor_id WHERE r.copy_id = c.id), '[]'::jsonb),
	'beats', COALESCE((SELECT jsonb_agg((COALESCE(to_jsonb(sb), '{}'::jsonb) - 'id' - 'content_id' - 'notes') || jsonb_build_object('position', cb.position, 'source_notes', sb.notes,
			'new_background', cb.background, 'new_background_asset_id', cb.background_asset_id, 'copy_notes', cb.notes) ORDER BY cb.position)
		FROM copy_beats cb LEFT JOIN content_beats sb ON sb.content_id = c.content_id AND sb.position = cb.position WHERE cb.copy_id = c.id), '[]'::jsonb))
	FROM copies c WHERE c.id = $1`

func (l *Library) GetCopy(ctx context.Context, id int64) (map[string]any, error) {
	// the source breakdown can grow after the copy was made: add a slot for every source beat that has none yet
	if _, err := l.pool.Exec(ctx, `INSERT INTO copy_beats (copy_id, position)
		SELECT c.id, sb.position FROM copies c JOIN content_beats sb ON sb.content_id = c.content_id WHERE c.id = $1
		ON CONFLICT (copy_id, position) DO NOTHING`, id); err != nil {
		return nil, err
	}
	var raw []byte
	err := l.pool.QueryRow(ctx, copyOne, id).Scan(&raw)
	if err == pgx.ErrNoRows {
		return nil, &UserError{Msg: "copy not found", NotFound: true}
	}
	if err != nil {
		return nil, err
	}
	var out map[string]any
	return out, json.Unmarshal(raw, &out)
}

func (l *Library) UpdateCopy(ctx context.Context, id int64, in CopyUpdate) (map[string]any, error) {
	if _, err := l.GetCopy(ctx, id); err != nil {
		return nil, err
	}
	sets, vals := []string{"updated_at = now()"}, []any{id}
	add := func(col string, v any) {
		vals = append(vals, v)
		sets = append(sets, fmt.Sprintf("%s = $%d", col, len(vals)))
	}
	if in.Title != nil {
		if strings.TrimSpace(*in.Title) == "" {
			return nil, bad("title is required")
		}
		add("title", strings.TrimSpace(*in.Title))
	}
	if in.Status != nil {
		if !copyStatuses[*in.Status] {
			return nil, bad("status must be draft, ready or produced")
		}
		add("status", *in.Status)
	}
	if in.Notes != nil {
		add("notes", *in.Notes)
	}
	if in.OutputAssetID != nil {
		if *in.OutputAssetID == 0 {
			add("output_asset_id", nil)
		} else {
			if err := l.checkAsset(ctx, *in.OutputAssetID, "video"); err != nil {
				return nil, err
			}
			add("output_asset_id", *in.OutputAssetID)
		}
	}
	if in.Archived != nil {
		if *in.Archived {
			sets = append(sets, "archived_at = COALESCE(archived_at, now())")
		} else {
			sets = append(sets, "archived_at = NULL")
		}
	}
	tx, err := l.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "UPDATE copies SET "+strings.Join(sets, ", ")+" WHERE id = $1", vals...); err != nil {
		return nil, err
	}
	if err := l.applyRoles(ctx, tx, id, in.Roles); err != nil {
		return nil, err
	}
	if err := l.applyBeats(ctx, tx, id, in.Beats); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return l.GetCopy(ctx, id)
}

func (l *Library) ArchiveCopy(ctx context.Context, id int64) error {
	tag, err := l.pool.Exec(ctx, "UPDATE copies SET archived_at = COALESCE(archived_at, now()) WHERE id = $1", id)
	if err == nil && tag.RowsAffected() == 0 {
		return &UserError{Msg: "copy not found", NotFound: true}
	}
	return err
}

// ListCopies returns summaries with how many roles already have an actor.
func (l *Library) ListCopies(ctx context.Context, query, status string, archived bool, limit, offset int) ([]map[string]any, int, error) {
	where, args := []string{"c.archived_at IS NULL"}, []any{}
	if archived {
		where[0] = "c.archived_at IS NOT NULL"
	}
	if status != "" {
		if !copyStatuses[status] {
			return nil, 0, bad("status must be draft, ready or produced")
		}
		args = append(args, status)
		where = append(where, fmt.Sprintf("c.status = $%d", len(args)))
	}
	if q := strings.TrimSpace(query); q != "" {
		args = append(args, "%"+q+"%")
		where = append(where, fmt.Sprintf("(c.title ILIKE $%d OR ct.title ILIKE $%d)", len(args), len(args)))
	}
	if limit < 1 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	cond := " WHERE " + strings.Join(where, " AND ")
	from := " FROM copies c JOIN contents ct ON ct.id = c.content_id"
	var total int
	if err := l.pool.QueryRow(ctx, "SELECT count(*)"+from+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := l.pool.Query(ctx, `SELECT to_jsonb(c) || jsonb_build_object(
		'archived', c.archived_at IS NOT NULL, 'source_title', ct.title, 'source_url', ct.url, 'storyboard_asset_id', ct.storyboard_asset_id,
		'roles_total', (SELECT count(*) FROM copy_roles r WHERE r.copy_id = c.id),
		'roles_filled', (SELECT count(*) FROM copy_roles r WHERE r.copy_id = c.id AND r.actor_id IS NOT NULL),
		'beats_total', (SELECT count(*) FROM copy_beats b WHERE b.copy_id = c.id),
		'beats_filled', (SELECT count(*) FROM copy_beats b WHERE b.copy_id = c.id AND (b.background <> '' OR b.background_asset_id IS NOT NULL)))`+
		from+cond+fmt.Sprintf(" ORDER BY c.id DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, 0, err
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, 0, err
		}
		out = append(out, m)
	}
	return out, total, rows.Err()
}
