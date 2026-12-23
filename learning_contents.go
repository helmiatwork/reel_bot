package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// LearningContent is study material: a source (video URL) kept with its transcript and the
// user's own notes, so it can be searched and reread later. Not the same as a Learning (a note on
// what works for making videos).
type LearningContent struct {
	ID               int64     `json:"id"`
	URL              string    `json:"url"`
	Title            string    `json:"title"`
	Channel          string    `json:"channel"`
	Summary          string    `json:"summary"`
	Notes            string    `json:"notes"`
	Tags             []string  `json:"tags"`
	Transcript       string    `json:"transcript,omitempty"`
	TranscriptSource string    `json:"transcript_source"`
	CreatedAt        time.Time `json:"created_at"`
	Archived         bool      `json:"archived"`
}

// Transcript is left out of lists (it is long); GetLearningContent returns it.
const lcCols = "id, url, title, channel, summary, notes, tags, transcript_source, created_at, (archived_at IS NOT NULL)"

func initLearningContents(ctx context.Context, l *Library) error {
	_, err := l.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS learning_contents (
		id                BIGSERIAL PRIMARY KEY,
		url               TEXT NOT NULL UNIQUE,
		title             TEXT NOT NULL,
		channel           TEXT NOT NULL DEFAULT '',
		summary           TEXT NOT NULL DEFAULT '',
		notes             TEXT NOT NULL DEFAULT '',
		tags              TEXT[] NOT NULL DEFAULT '{}',
		transcript        TEXT NOT NULL DEFAULT '',
		transcript_source TEXT NOT NULL DEFAULT '',
		created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
		archived_at       TIMESTAMPTZ
	)`)
	return err
}

func scanLearningContent(row pgx.Row, withTranscript bool) (LearningContent, error) {
	var v LearningContent
	dest := []any{&v.ID, &v.URL, &v.Title, &v.Channel, &v.Summary, &v.Notes, &v.Tags, &v.TranscriptSource, &v.CreatedAt, &v.Archived}
	if withTranscript {
		dest = append(dest, &v.Transcript)
	}
	err := row.Scan(dest...)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, &UserError{Msg: "learning content not found", NotFound: true}
	}
	return v, err
}

// AddLearningContent stores one source. Empty title/channel come from yt-dlp; an empty transcript
// is taken from the video's captions (best effort: a video without captions is stored without one).
func (l *Library) AddLearningContent(ctx context.Context, srcURL, title, channel, summary, notes string, tags []string, transcript string) (LearningContent, error) {
	u, err := url.Parse(strings.TrimSpace(srcURL))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return LearningContent{}, bad("url must be http(s)")
	}
	srcURL = u.String()
	if len(summary) > maxSummary {
		return LearningContent{}, bad("summary is longer than %d characters", maxSummary)
	}
	if len(notes) > maxDescription || len(transcript) > maxDescription {
		return LearningContent{}, bad("notes or transcript is too large")
	}
	if strings.TrimSpace(title) == "" || strings.TrimSpace(channel) == "" {
		if out, err := exec.CommandContext(ctx, "yt-dlp", "--skip-download", "--no-warnings", "--print", "%(title)s\n%(channel)s", "--", srcURL).Output(); err == nil {
			parts := strings.SplitN(strings.TrimSpace(string(out)), "\n", 2)
			if strings.TrimSpace(title) == "" {
				title = parts[0]
			}
			if len(parts) == 2 && strings.TrimSpace(channel) == "" {
				channel = parts[1]
			}
		}
	}
	if strings.TrimSpace(title) == "" {
		return LearningContent{}, bad("title is required (yt-dlp could not read it)")
	}
	source := ""
	if transcript != "" {
		source = "manual"
	} else if segs, err := captionSegments(ctx, srcURL); err == nil {
		var b strings.Builder
		for _, s := range segs {
			b.WriteString(s.Text + "\n")
		}
		transcript, source = strings.TrimSpace(b.String()), "captions"
	}
	if tags == nil {
		tags = []string{}
	}
	v, err := scanLearningContent(l.pool.QueryRow(ctx,
		`INSERT INTO learning_contents (url, title, channel, summary, notes, tags, transcript, transcript_source)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING `+lcCols+`, transcript`,
		srcURL, strings.TrimSpace(title), strings.TrimSpace(channel), summary, notes, tags, transcript, source), true)
	if err != nil && strings.Contains(err.Error(), "learning_contents_url_key") {
		return LearningContent{}, bad("this url is already stored")
	}
	return v, err
}

func (l *Library) GetLearningContent(ctx context.Context, id int64) (LearningContent, error) {
	return scanLearningContent(l.pool.QueryRow(ctx, "SELECT "+lcCols+", transcript FROM learning_contents WHERE id=$1", id), true)
}

func (l *Library) ListLearningContents(ctx context.Context, query string, archived bool, limit, offset int) ([]LearningContent, int, error) {
	where, args := "archived_at IS NULL", []any{}
	if archived {
		where = "archived_at IS NOT NULL"
	}
	if q := strings.TrimSpace(query); q != "" {
		args = append(args, "%"+q+"%")
		where += " AND (title ILIKE $1 OR channel ILIKE $1 OR summary ILIKE $1 OR notes ILIKE $1 OR transcript ILIKE $1 OR array_to_string(tags, ' ') ILIKE $1)"
	}
	if limit < 1 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	var total int
	if err := l.pool.QueryRow(ctx, "SELECT count(*) FROM learning_contents WHERE "+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := l.pool.Query(ctx, fmt.Sprintf("SELECT %s FROM learning_contents WHERE %s ORDER BY id DESC LIMIT $%d OFFSET $%d", lcCols, where, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []LearningContent{}
	for rows.Next() {
		v, err := scanLearningContent(rows, false)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, v)
	}
	return out, total, rows.Err()
}

func (l *Library) ArchiveLearningContent(ctx context.Context, id int64) error {
	tag, err := l.pool.Exec(ctx, "UPDATE learning_contents SET archived_at = now() WHERE id=$1 AND archived_at IS NULL", id)
	if err == nil && tag.RowsAffected() == 0 {
		return &UserError{Msg: "learning content not found", NotFound: true}
	}
	return err
}
