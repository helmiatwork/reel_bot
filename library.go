package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Asset is one curated raw file (video, audio or image). Descriptions are written by the agent (MCP) or the user (UI);
// nothing here calls an AI.
type Asset struct {
	ID          int64     `json:"id"`
	Kind        string    `json:"kind"`
	Path        string    `json:"path"`
	URL         *string   `json:"url"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Tags        []string  `json:"tags"`
	Status      string    `json:"status"`
	SHA256      string    `json:"sha256"`
	DurationSec *int      `json:"duration_sec"`
	CreatedAt   time.Time `json:"created_at"`
	Archived    bool      `json:"archived"`
}

// UserError carries a message that is safe to show to the caller. NotFound maps to HTTP 404.
type UserError struct {
	Msg      string
	NotFound bool
}

func (e *UserError) Error() string { return e.Msg }

func bad(format string, a ...any) error { return &UserError{Msg: fmt.Sprintf(format, a...)} }

const cols = "id, kind, path, url, title, description, tags, status, sha256, duration_sec, created_at, (archived_at IS NOT NULL)"

type Library struct {
	pool *pgxpool.Pool
	dir  string
}

func OpenLibrary(ctx context.Context, dsn, dir string) (*Library, error) {
	if dsn == "" {
		return nil, errors.New("DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, err
	}
	l := &Library{pool: pool, dir: dir}
	// v1 called the table video_assets; rename it once (plain SQL: no plpgsql needed).
	var hasNew, hasOld bool
	if err = pool.QueryRow(ctx, "SELECT to_regclass('media_assets') IS NOT NULL, to_regclass('video_assets') IS NOT NULL").Scan(&hasNew, &hasOld); err != nil {
		return l, err
	}
	if !hasNew && hasOld {
		if _, err = pool.Exec(ctx, "ALTER TABLE video_assets RENAME TO media_assets"); err != nil {
			return l, err
		}
	}
	_, err = pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS media_assets (
		id           BIGSERIAL PRIMARY KEY,
		kind         TEXT NOT NULL DEFAULT 'video' CHECK (kind IN ('video','audio','image')),
		path         TEXT NOT NULL,
		url          TEXT,
		title        TEXT NOT NULL DEFAULT '',
		description  TEXT NOT NULL DEFAULT '',
		tags         TEXT[] NOT NULL DEFAULT '{}',
		status       TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','approved')),
		sha256       TEXT NOT NULL UNIQUE,
		duration_sec INTEGER,
		created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
	)`)
	if err != nil {
		return l, err
	}
	_, err = pool.Exec(ctx, `ALTER TABLE media_assets ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT 'video' CHECK (kind IN ('video','audio','image'))`)
	if err != nil {
		return l, err
	}
	if _, err = pool.Exec(ctx, `ALTER TABLE media_assets ADD COLUMN IF NOT EXISTS archived_at TIMESTAMPTZ`); err != nil {
		return l, err
	}
	if err = initIntel(ctx, l); err != nil {
		return nil, err
	}
	if err = initJobs(ctx, l); err != nil {
		return nil, err
	}
	if err = initLearnings(ctx, l); err != nil {
		return l, err
	}
	if err = initLearningContents(ctx, l); err != nil {
		return nil, err
	}
	if err = initContents(ctx, l); err != nil {
		return nil, err
	}
	if err = initActors(ctx, l); err != nil {
		return nil, err
	}
	if err = initCopies(ctx, l); err != nil {
		return nil, err
	}
	return l, initProductions(ctx, l)
}

func scan(row pgx.Row) (Asset, error) {
	var v Asset
	err := row.Scan(&v.ID, &v.Kind, &v.Path, &v.URL, &v.Title, &v.Description, &v.Tags, &v.Status, &v.SHA256, &v.DurationSec, &v.CreatedAt, &v.Archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, &UserError{Msg: "asset not found", NotFound: true}
	}
	if v.Tags == nil {
		v.Tags = []string{}
	}
	return v, err
}

var kindExts = map[string]string{
	".mp4": "video", ".webm": "video", ".mov": "video", ".mkv": "video", ".m4v": "video",
	".mp3": "audio", ".wav": "audio", ".m4a": "audio", ".aac": "audio", ".ogg": "audio", ".flac": "audio", ".opus": "audio",
	".jpg": "image", ".jpeg": "image", ".png": "image", ".gif": "image", ".webp": "image", // no .svg: it can carry script
}

// kindOf maps a file name to video, audio or image; "" when the type is not accepted.
func kindOf(name string) string { return kindExts[strings.ToLower(filepath.Ext(name))] }

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safeName(name string) string {
	s := strings.Trim(unsafeName.ReplaceAllString(filepath.Base(name), "_"), "._")
	if s == "" {
		s = "video"
	}
	if len(s) > 80 {
		s = s[len(s)-80:]
	}
	return s
}

func hashFile(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func duration(p string) *int {
	if kindOf(p) == "image" {
		return nil
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format=duration", "-of", "default=nw=1:nk=1", p).Output()
	if err != nil {
		return nil
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		return nil
	}
	d := int(f + 0.5)
	return &d
}

func place(src, dest string, move bool) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dest)
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	if move {
		os.Remove(src)
	}
	return nil
}

// relPath is the library-relative file path: one folder per kind (video/, audio/, image/).
func relPath(kind, sum, src string) string {
	return filepath.Join(kind, sum[:10]+"_"+safeName(src))
}

// AddFile copies (or moves) a local video into the library as a pending row.
func (l *Library) AddFile(ctx context.Context, src, title, srcURL string, move bool) (Asset, error) {
	if st, err := os.Stat(src); err != nil || st.IsDir() {
		return Asset{}, bad("file not found: %s", src)
	}
	kind := kindOf(src)
	if kind == "" {
		return Asset{}, bad("unsupported file type (video .mp4 .webm .mov .mkv .m4v, audio .mp3 .wav .m4a .aac .ogg .flac .opus, image .jpg .png .gif .webp)")
	}
	sum, err := hashFile(src)
	if err != nil {
		return Asset{}, err
	}
	var dupID int64
	if err := l.pool.QueryRow(ctx, "SELECT id FROM media_assets WHERE sha256 = $1", sum).Scan(&dupID); err == nil {
		return Asset{}, bad("duplicate of video %d", dupID)
	}
	rel := relPath(kind, sum, src)
	dest := filepath.Join(l.dir, rel)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return Asset{}, err
	}
	if err := place(src, dest, move); err != nil {
		return Asset{}, err
	}
	if title == "" {
		title = strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))
	}
	var u *string
	if srcURL != "" {
		u = &srcURL
	}
	v, err := scan(l.pool.QueryRow(ctx,
		"INSERT INTO media_assets (kind, path, url, title, sha256, duration_sec) VALUES ($1,$2,$3,$4,$5,$6) RETURNING "+cols,
		kind, rel, u, title, sum, duration(dest)))
	if err != nil {
		os.Remove(dest)
	}
	return v, err
}

func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return bad("url must be http(s)")
	}
	return nil
}

// AddURL downloads a URL (synchronous) and adds it as a pending row. kind video (default) and audio use
// yt-dlp; kind image fetches a direct image URL.
func (l *Library) AddURL(ctx context.Context, rawURL, title, kind string, allowLowRes bool) (Asset, error) {
	if err := checkURL(rawURL); err != nil {
		return Asset{}, err
	}
	if kind != "" && kind != "video" && kind != "audio" && kind != "image" {
		return Asset{}, bad("kind must be video, audio or image")
	}
	if kind == "image" {
		return l.addImageURL(ctx, rawURL, title)
	}
	tmp, err := os.MkdirTemp("", "reelbot-dl-")
	if err != nil {
		return Asset{}, err
	}
	defer os.RemoveAll(tmp)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	args := []string{"--no-playlist", "-f", "bv*+ba/b", "--merge-output-format", "mp4"}
	if kind == "audio" {
		args = []string{"--no-playlist", "-x", "--audio-format", "mp3"}
	}
	args = append(args, "-o", filepath.Join(tmp, "%(id)s.%(ext)s"), "--", rawURL)
	out, err := exec.CommandContext(ctx, "yt-dlp", args...).CombinedOutput()
	files, _ := filepath.Glob(filepath.Join(tmp, "*"))
	if err != nil || len(files) == 0 {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		return Asset{}, bad("yt-dlp failed: %s", lines[len(lines)-1])
	}
	// Downloaded video must be at least minVideoSide on its short side unless the caller overrides.
	if kind != "audio" && !allowLowRes {
		if side := minSide(files[0]); side > 0 && side < minVideoSide {
			return Asset{}, bad("video is %dp, below the %dp minimum; set allow_low_res to import it anyway", side, minVideoSide)
		}
	}
	return l.AddFile(ctx, files[0], title, rawURL, true)
}

// minVideoSide is the smallest accepted short side (720p) for a downloaded video.
const minVideoSide = 720

// minSide returns the short side of the first video stream in pixels, or 0 when it cannot be read.
func minSide(p string) int {
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "stream=width,height", "-of", "csv=p=0", p).Output()
	if err != nil {
		return 0
	}
	wh := strings.Split(strings.TrimSpace(string(out)), ",")
	if len(wh) != 2 {
		return 0
	}
	w, _ := strconv.Atoi(wh[0])
	h, _ := strconv.Atoi(wh[1])
	return min(w, h)
}

// List returns one page plus the total number of matches.
func (l *Library) List(ctx context.Context, query, status, kind string, archived bool, limit, offset int) ([]Asset, int, error) {
	where, args := []string{"archived_at IS NULL"}, []any{}
	if archived {
		where[0] = "archived_at IS NOT NULL"
	}
	if status != "" {
		if status != "pending" && status != "approved" {
			return nil, 0, bad("status must be pending or approved")
		}
		args = append(args, status)
		where = append(where, fmt.Sprintf("status = $%d", len(args)))
	}
	if kind != "" {
		if kind != "video" && kind != "audio" && kind != "image" {
			return nil, 0, bad("kind must be video, audio or image")
		}
		args = append(args, kind)
		where = append(where, fmt.Sprintf("kind = $%d", len(args)))
	}
	if q := strings.TrimSpace(query); q != "" {
		// shortcut: no index, a seq scan is fine for a hand-curated library; add a GIN index past ~10k rows
		doc := "(title || ' ' || description || ' ' || array_to_string(tags, ' '))"
		args = append(args, q, "%"+q+"%")
		n := len(args)
		where = append(where, fmt.Sprintf("(to_tsvector('simple', %s) @@ plainto_tsquery('simple', $%d) OR %s ILIKE $%d)", doc, n-1, doc, n))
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
	if err := l.pool.QueryRow(ctx, "SELECT count(*) FROM media_assets"+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	sql := "SELECT " + cols + " FROM media_assets" + cond + fmt.Sprintf(" ORDER BY id DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	rows, err := l.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	vs := []Asset{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, 0, err
		}
		vs = append(vs, v)
	}
	return vs, total, rows.Err()
}

func (l *Library) Get(ctx context.Context, id int64) (Asset, error) {
	return scan(l.pool.QueryRow(ctx, "SELECT "+cols+" FROM media_assets WHERE id = $1", id))
}

// UpdateInput: nil fields are left unchanged.
type UpdateInput struct {
	Title       *string   `json:"title"`
	Description *string   `json:"description"`
	Tags        *[]string `json:"tags"`
	Status      *string   `json:"status"`
	Archived    *bool     `json:"archived"`
}

func (l *Library) Update(ctx context.Context, id int64, in UpdateInput) (Asset, error) {
	cur, err := l.Get(ctx, id)
	if err != nil {
		return cur, err
	}
	if in.Status != nil && *in.Status != "pending" && *in.Status != "approved" {
		return cur, bad("status must be pending or approved")
	}
	desc, status := cur.Description, cur.Status
	if in.Description != nil {
		desc = strings.TrimSpace(*in.Description)
	}
	if in.Status != nil {
		status = *in.Status
	}
	if status == "approved" && desc == "" {
		return cur, bad("description is required before approving")
	}
	title, tags := cur.Title, cur.Tags
	if in.Title != nil {
		title = strings.TrimSpace(*in.Title)
	}
	if in.Tags != nil {
		tags = []string{}
		for _, t := range *in.Tags {
			if t = strings.TrimSpace(t); t != "" {
				tags = append(tags, t)
			}
		}
	}
	return scan(l.pool.QueryRow(ctx,
		"UPDATE media_assets SET title=$1, description=$2, tags=$3, status=$4, archived_at = CASE WHEN $5::boolean IS NULL THEN archived_at WHEN $5 THEN COALESCE(archived_at, now()) ELSE NULL END WHERE id=$6 RETURNING "+cols,
		title, desc, tags, status, in.Archived, id))
}

// FilePath resolves the video file, refusing paths that leave the library folder.
func (l *Library) FilePath(ctx context.Context, id int64) (string, error) {
	v, err := l.Get(ctx, id)
	if err != nil {
		return "", err
	}
	// Rows from before the per-kind folders hold a bare file name; new ones hold kind/name.
	if !filepath.IsLocal(v.Path) {
		return "", bad("path escapes the library folder")
	}
	return filepath.Join(l.dir, v.Path), nil
}

// Archive hides an asset from lists; the row and the file are kept. Restore it with Update(Archived: false).
func (l *Library) Archive(ctx context.Context, id int64) error {
	tag, err := l.pool.Exec(ctx, "UPDATE media_assets SET archived_at = COALESCE(archived_at, now()) WHERE id = $1", id)
	if err == nil && tag.RowsAffected() == 0 {
		return &UserError{Msg: "asset not found", NotFound: true}
	}
	return err
}

var imageTypes = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/gif": ".gif", "image/webp": ".webp"}

// addImageURL downloads a direct image link (not a web page) with a 50 MB cap.
func (l *Library) addImageURL(ctx context.Context, rawURL, title string) (Asset, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return Asset{}, bad("invalid url")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return Asset{}, bad("download failed: %v", err)
	}
	defer resp.Body.Close()
	ext := imageTypes[strings.ToLower(strings.TrimSpace(strings.SplitN(resp.Header.Get("Content-Type"), ";", 2)[0]))]
	if resp.StatusCode != 200 || ext == "" {
		return Asset{}, bad("url is not a direct image (jpg, png, gif, webp); got HTTP %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	f, err := os.CreateTemp("", "reelbot-img-*"+ext)
	if err != nil {
		return Asset{}, err
	}
	defer os.Remove(f.Name())
	n, err := io.Copy(f, io.LimitReader(resp.Body, 50<<20+1))
	f.Close()
	if err != nil || n > 50<<20 {
		return Asset{}, bad("image download failed or larger than 50 MB")
	}
	return l.AddFile(ctx, f.Name(), title, rawURL, false)
}
