package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Actor is a named person or character with reference media: library assets of kind image or video.
// Media is ordered; the first item is the cover shown on cards.
type Actor struct {
	ID          int64        `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Tags        []string     `json:"tags"`
	Media       []ActorMedia `json:"media"`
	CreatedAt   time.Time    `json:"created_at"`
	UpdatedAt   time.Time    `json:"updated_at"`
	Archived    bool         `json:"archived"`
}

type ActorMedia struct {
	ID    int64  `json:"id"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
}

const actorCols = "id, name, description, tags, created_at, updated_at, (archived_at IS NOT NULL)"

func initActors(ctx context.Context, l *Library) error {
	for _, q := range []string{
		`CREATE TABLE IF NOT EXISTS actors (
			id          BIGSERIAL PRIMARY KEY,
			name        TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			tags        TEXT[] NOT NULL DEFAULT '{}',
			created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
			archived_at TIMESTAMPTZ
		)`,
		`ALTER TABLE actors ADD COLUMN IF NOT EXISTS tags TEXT[] NOT NULL DEFAULT '{}'`,
		`CREATE TABLE IF NOT EXISTS actor_media (
			actor_id BIGINT NOT NULL REFERENCES actors(id),
			asset_id BIGINT NOT NULL REFERENCES media_assets(id),
			position INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (actor_id, asset_id)
		)`,
	} {
		if _, err := l.pool.Exec(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func scanActor(row pgx.Row) (Actor, error) {
	var a Actor
	err := row.Scan(&a.ID, &a.Name, &a.Description, &a.Tags, &a.CreatedAt, &a.UpdatedAt, &a.Archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return a, &UserError{Msg: "actor not found", NotFound: true}
	}
	a.Media = []ActorMedia{}
	if a.Tags == nil {
		a.Tags = []string{}
	}
	return a, err
}

// fillMedia loads the media of the given actors in one query.
func (l *Library) fillMedia(ctx context.Context, actors []Actor) error {
	if len(actors) == 0 {
		return nil
	}
	ids := make([]int64, len(actors))
	idx := map[int64]int{}
	for i, a := range actors {
		ids[i], idx[a.ID] = a.ID, i
	}
	rows, err := l.pool.Query(ctx, `SELECT am.actor_id, m.id, m.kind, m.title FROM actor_media am
		JOIN media_assets m ON m.id = am.asset_id WHERE am.actor_id = ANY($1) ORDER BY am.actor_id, am.position, m.id`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var aid int64
		var m ActorMedia
		if err := rows.Scan(&aid, &m.ID, &m.Kind, &m.Title); err != nil {
			return err
		}
		actors[idx[aid]].Media = append(actors[idx[aid]].Media, m)
	}
	return rows.Err()
}

// checkMedia accepts only existing image or video assets.
func (l *Library) checkMedia(ctx context.Context, assetIDs []int64) error {
	var n int
	if err := l.pool.QueryRow(ctx, "SELECT count(DISTINCT id) FROM media_assets WHERE id = ANY($1) AND kind IN ('image','video')", assetIDs).Scan(&n); err != nil {
		return err
	}
	distinct := map[int64]bool{}
	for _, id := range assetIDs {
		distinct[id] = true
	}
	if n != len(distinct) {
		return bad("media must be existing image or video assets")
	}
	return nil
}

// setMedia replaces the media list.
func (l *Library) setMedia(ctx context.Context, actorID int64, assetIDs []int64) error {
	if err := l.checkMedia(ctx, assetIDs); err != nil {
		return err
	}
	seen := map[int64]bool{}
	clean := []int64{}
	for _, id := range assetIDs {
		if !seen[id] {
			seen[id] = true
			clean = append(clean, id)
		}
	}
	tx, err := l.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "DELETE FROM actor_media WHERE actor_id = $1", actorID); err != nil {
		return err
	}
	for i, id := range clean {
		if _, err := tx.Exec(ctx, "INSERT INTO actor_media (actor_id, asset_id, position) VALUES ($1,$2,$3)", actorID, id, i); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// cleanTags trims, lowercases and dedupes.
func cleanTags(in []string) []string {
	out, seen := []string{}, map[string]bool{}
	for _, t := range in {
		if t = strings.ToLower(strings.TrimSpace(t)); t != "" && !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	return out
}

func (l *Library) AddActor(ctx context.Context, name, description string, tags []string, media []int64) (Actor, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Actor{}, bad("name is required")
	}
	desc, err := cleanSummary(description)
	if err != nil {
		return Actor{}, err
	}
	if err := l.checkMedia(ctx, media); err != nil {
		return Actor{}, err
	}
	a, err := scanActor(l.pool.QueryRow(ctx, "INSERT INTO actors (name, description, tags) VALUES ($1,$2,$3) RETURNING "+actorCols, name, desc, cleanTags(tags)))
	if err != nil {
		return a, err
	}
	if err := l.setMedia(ctx, a.ID, media); err != nil {
		return a, err
	}
	return l.GetActor(ctx, a.ID)
}

func (l *Library) GetActor(ctx context.Context, id int64) (Actor, error) {
	a, err := scanActor(l.pool.QueryRow(ctx, "SELECT "+actorCols+" FROM actors WHERE id = $1", id))
	if err != nil {
		return a, err
	}
	list := []Actor{a}
	err = l.fillMedia(ctx, list)
	return list[0], err
}

func (l *Library) ListActors(ctx context.Context, query string, archived bool, limit, offset int) ([]Actor, int, error) {
	where, args := "archived_at IS NULL", []any{}
	if archived {
		where = "archived_at IS NOT NULL"
	}
	if q := strings.TrimSpace(query); q != "" {
		args = append(args, "%"+q+"%")
		where += fmt.Sprintf(" AND (name ILIKE $%d OR description ILIKE $%d OR array_to_string(tags, ' ') ILIKE $%d)", len(args), len(args), len(args))
	}
	if limit < 1 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	var total int
	if err := l.pool.QueryRow(ctx, "SELECT count(*) FROM actors WHERE "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := l.pool.Query(ctx, "SELECT "+actorCols+" FROM actors WHERE "+where+
		fmt.Sprintf(" ORDER BY id DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Actor{}
	for rows.Next() {
		a, err := scanActor(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, total, l.fillMedia(ctx, out)
}

// ActorUpdate: nil fields are left unchanged. Media replaces the whole list when set.
type ActorUpdate struct {
	Name        *string   `json:"name"`
	Description *string   `json:"description"`
	Tags        *[]string `json:"tags"`
	Media       *[]int64  `json:"media"`
	Archived    *bool     `json:"archived"`
}

func (l *Library) UpdateActor(ctx context.Context, id int64, in ActorUpdate) (Actor, error) {
	cur, err := l.GetActor(ctx, id)
	if err != nil {
		return cur, err
	}
	name, desc, tags := cur.Name, cur.Description, cur.Tags
	if in.Tags != nil {
		tags = cleanTags(*in.Tags)
	}
	if in.Name != nil {
		if name = strings.TrimSpace(*in.Name); name == "" {
			return cur, bad("name is required")
		}
	}
	if in.Description != nil {
		if desc, err = cleanSummary(*in.Description); err != nil {
			return cur, err
		}
	}
	if in.Media != nil {
		if err := l.setMedia(ctx, id, *in.Media); err != nil {
			return cur, err
		}
	}
	_, err = l.pool.Exec(ctx, "UPDATE actors SET name=$1, description=$2, tags=$3, updated_at=now(), archived_at = CASE WHEN $4::boolean IS NULL THEN archived_at WHEN $4 THEN COALESCE(archived_at, now()) ELSE NULL END WHERE id=$5", name, desc, tags, in.Archived, id)
	if err != nil {
		return cur, err
	}
	return l.GetActor(ctx, id)
}

// ArchiveActor hides an actor from lists; the row and its media links are kept.
func (l *Library) ArchiveActor(ctx context.Context, id int64) error {
	tag, err := l.pool.Exec(ctx, "UPDATE actors SET archived_at = COALESCE(archived_at, now()) WHERE id = $1", id)
	if err == nil && tag.RowsAffected() == 0 {
		return &UserError{Msg: "actor not found", NotFound: true}
	}
	return err
}
