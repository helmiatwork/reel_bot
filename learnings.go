package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/microcosm-cc/bluemonday"
)

// Learning is a note about what works, from one of two sources. Description is rich HTML,
// sanitized on every write so it is safe to render in the dashboard.
type Learning struct {
	ID          int64  `json:"id"`
	Source      string `json:"source"`
	Title       string `json:"title"`
	Summary     string `json:"summary"`
	Description string `json:"description"`
	// StoryboardAssetID: optional image asset (library) shown by the Storyboard button.
	StoryboardAssetID *int64    `json:"storyboard_asset_id"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
	Archived          bool      `json:"archived"`
	ContentCount      int       `json:"content_count"`
}

const learningCols = "id, source, title, summary, description, storyboard_asset_id, created_at, updated_at, (archived_at IS NOT NULL), (SELECT count(*) FROM contents c WHERE c.content_type_id = learnings.id AND c.archived_at IS NULL)"
const maxDescription = 500_000
const maxSummary = 1000

var htmlPolicy = bluemonday.UGCPolicy()

func initLearnings(ctx context.Context, l *Library) error {
	_, err := l.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS learnings (
		id          BIGSERIAL PRIMARY KEY,
		source      TEXT NOT NULL CHECK (source IN ('social_media','competitor','content_type')),
		title       TEXT NOT NULL,
		summary     TEXT NOT NULL DEFAULT '',
		description TEXT NOT NULL DEFAULT '',
		created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
		updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
	)`)
	if err != nil {
		return err
	}
	_, err = l.pool.Exec(ctx, "ALTER TABLE learnings ADD COLUMN IF NOT EXISTS summary TEXT NOT NULL DEFAULT ''")
	if err != nil {
		return err
	}
	// widen the source check for tables created before content_type existed
	if _, err = l.pool.Exec(ctx, `ALTER TABLE learnings DROP CONSTRAINT IF EXISTS learnings_source_check,
		ADD CONSTRAINT learnings_source_check CHECK (source IN ('social_media','competitor','content_type'))`); err != nil {
		return err
	}
	if _, err = l.pool.Exec(ctx, "ALTER TABLE learnings ADD COLUMN IF NOT EXISTS archived_at TIMESTAMPTZ"); err != nil {
		return err
	}
	_, err = l.pool.Exec(ctx, "ALTER TABLE learnings ADD COLUMN IF NOT EXISTS storyboard_asset_id BIGINT REFERENCES media_assets(id)")
	return err
}

func scanLearning(row pgx.Row) (Learning, error) {
	var v Learning
	err := row.Scan(&v.ID, &v.Source, &v.Title, &v.Summary, &v.Description, &v.StoryboardAssetID, &v.CreatedAt, &v.UpdatedAt, &v.Archived, &v.ContentCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, &UserError{Msg: "learning not found", NotFound: true}
	}
	return v, err
}

func checkSource(s string) error {
	if s != "social_media" && s != "competitor" && s != "content_type" {
		return bad("source must be social_media, competitor or content_type")
	}
	return nil
}

// cleanSummary: plain text only, one short paragraph shown on the list cards.
func cleanSummary(s string) (string, error) {
	s = strings.TrimSpace(s)
	if len([]rune(s)) > maxSummary {
		return "", bad("summary is longer than %d characters", maxSummary)
	}
	return s, nil
}

func cleanDescription(d string) (string, error) {
	if len(d) > maxDescription {
		return "", bad("description is too large")
	}
	return htmlPolicy.Sanitize(d), nil
}

func (l *Library) AddLearning(ctx context.Context, source, title, summary, description string) (Learning, error) {
	if err := checkSource(source); err != nil {
		return Learning{}, err
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return Learning{}, bad("title is required")
	}
	sum, err := cleanSummary(summary)
	if err != nil {
		return Learning{}, err
	}
	desc, err := cleanDescription(description)
	if err != nil {
		return Learning{}, err
	}
	return scanLearning(l.pool.QueryRow(ctx,
		"INSERT INTO learnings (source, title, summary, description) VALUES ($1,$2,$3,$4) RETURNING "+learningCols, source, title, sum, desc))
}

func (l *Library) ListLearnings(ctx context.Context, source, query string, archived bool, limit, offset int) ([]Learning, int, error) {
	where, args := []string{"archived_at IS NULL"}, []any{}
	if archived {
		where[0] = "archived_at IS NOT NULL"
	}
	if source != "" {
		if err := checkSource(source); err != nil {
			return nil, 0, err
		}
		args = append(args, source)
		where = append(where, fmt.Sprintf("source = $%d", len(args)))
	}
	if q := strings.TrimSpace(query); q != "" {
		args = append(args, "%"+q+"%")
		where = append(where, fmt.Sprintf("(title ILIKE $%d OR summary ILIKE $%d OR regexp_replace(description, '<[^>]*>', ' ', 'g') ILIKE $%d)", len(args), len(args), len(args)))
	}
	if limit < 1 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	cond := ""
	if len(where) > 0 {
		cond = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := l.pool.QueryRow(ctx, "SELECT count(*) FROM learnings"+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := l.pool.Query(ctx, "SELECT "+learningCols+" FROM learnings"+cond+
		fmt.Sprintf(" ORDER BY id DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Learning{}
	for rows.Next() {
		v, err := scanLearning(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, v)
	}
	return out, total, rows.Err()
}

func (l *Library) GetLearning(ctx context.Context, id int64) (Learning, error) {
	return scanLearning(l.pool.QueryRow(ctx, "SELECT "+learningCols+" FROM learnings WHERE id = $1", id))
}

// LearningUpdate: nil fields are left unchanged.
type LearningUpdate struct {
	Title       *string `json:"title"`
	Summary     *string `json:"summary"`
	Description *string `json:"description"`
	Archived    *bool   `json:"archived"`
	// StoryboardAssetID: nil = unchanged, 0 = clear, >0 = an existing image asset.
	StoryboardAssetID *int64 `json:"storyboard_asset_id"`
}

func (l *Library) UpdateLearning(ctx context.Context, id int64, in LearningUpdate) (Learning, error) {
	cur, err := l.GetLearning(ctx, id)
	if err != nil {
		return cur, err
	}
	title, sum, desc := cur.Title, cur.Summary, cur.Description
	if in.Title != nil {
		if title = strings.TrimSpace(*in.Title); title == "" {
			return cur, bad("title is required")
		}
	}
	if in.Summary != nil {
		if sum, err = cleanSummary(*in.Summary); err != nil {
			return cur, err
		}
	}
	if in.Description != nil {
		if desc, err = cleanDescription(*in.Description); err != nil {
			return cur, err
		}
	}
	sb := cur.StoryboardAssetID
	if in.StoryboardAssetID != nil {
		if *in.StoryboardAssetID == 0 {
			sb = nil
		} else {
			var n int
			if err := l.pool.QueryRow(ctx, "SELECT count(*) FROM media_assets WHERE id = $1 AND kind = 'image'", *in.StoryboardAssetID).Scan(&n); err != nil {
				return cur, err
			}
			if n == 0 {
				return cur, bad("storyboard must be an existing image asset")
			}
			sb = in.StoryboardAssetID
		}
	}
	return scanLearning(l.pool.QueryRow(ctx,
		"UPDATE learnings SET title=$1, summary=$2, description=$3, storyboard_asset_id=$6, updated_at=now(), archived_at = CASE WHEN $4::boolean IS NULL THEN archived_at WHEN $4 THEN COALESCE(archived_at, now()) ELSE NULL END WHERE id=$5 RETURNING "+learningCols, title, sum, desc, in.Archived, id, sb))
}

// ArchiveLearning hides a learning from lists; the row is kept. Restore with UpdateLearning(Archived: false).
func (l *Library) ArchiveLearning(ctx context.Context, id int64) error {
	tag, err := l.pool.Exec(ctx, "UPDATE learnings SET archived_at = COALESCE(archived_at, now()) WHERE id = $1", id)
	if err == nil && tag.RowsAffected() == 0 {
		return &UserError{Msg: "learning not found", NotFound: true}
	}
	return err
}
