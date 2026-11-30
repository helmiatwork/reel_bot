package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// A content is one source video that belongs to a content type (a learnings row with
// source=content_type). It stores every attribute of the video; content_beats holds its
// scene-by-scene breakdown. Columns are generated from the field registry below, so a new
// attribute is one line here (CREATE TABLE and ADD COLUMN IF NOT EXISTS both come from it).

type fieldKind int

const (
	fText fieldKind = iota
	fInt
	fNum
	fBool
	fTextArr
	fDate
	fJSON
	fImage
	fVideo
)

type spec struct {
	name string
	kind fieldKind
	enum []string
}

func txt(name string) spec              { return spec{name: name, kind: fText} }
func txe(name string, e ...string) spec { return spec{name: name, kind: fText, enum: e} }
func num(name string) spec              { return spec{name: name, kind: fInt} }
func flt(name string) spec              { return spec{name: name, kind: fNum} }
func bln(name string) spec              { return spec{name: name, kind: fBool} }
func arr(name string) spec              { return spec{name: name, kind: fTextArr} }

var contentSpecs = []spec{
	// source
	txt("variant"), txt("platform"), txt("url"), txt("video_ext_id"), txt("title"), txt("post_caption"), arr("tags"),
	txt("channel"), txt("channel_url"), {name: "published_at", kind: fDate}, num("views"), num("likes"), num("comments"), num("shares"),
	// technical
	flt("duration_sec"), num("width"), num("height"), flt("fps"), bln("has_audio"), flt("loudness_lufs"), flt("max_silence_sec"), num("shot_count"), flt("avg_shot_sec"),
	// narration
	txe("narration_kind", "narrator", "dialog", "music_only", "none"), txe("narration_voice", "human", "tts", "dub", "none"),
	txe("narration_person", "first", "third", "none"), txt("narration_lang"), num("word_count"), flt("words_per_sec"),
	txt("transcript"), txt("transcript_source"),
	// structure
	txt("premise"), txt("hook_type"), txt("hook_text"), txt("flow_type"), txt("ending_type"), txt("cta_text"), bln("is_loop"), txt("twist"),
	// visual
	txe("source_mix", "single", "compilation"), arr("characters"), arr("backgrounds"), txt("fixed_title"), txt("caption_style"),
	// audio
	txt("music"), txt("sfx"), bln("original_audio_kept"),
	// assets
	{name: "video_asset_id", kind: fVideo}, {name: "storyboard_asset_id", kind: fImage}, {name: "thumbnail_asset_id", kind: fImage},
	// notes
	txt("watermark"), txt("color_palette"), txt("title_style"), txt("editing_style"),
	txt("works"), txt("risks"), txt("notes"), {name: "extra", kind: fJSON},
}

var beatSpecs = []spec{
	flt("start_sec"), flt("end_sec"), txt("narration"), txt("caption"), txt("scene"), num("shot_count"), txt("characters"), txt("background"),
	txt("sfx"), txt("music"), txt("purpose"), {name: "frame_asset_id", kind: fImage}, txt("notes"),
	// shot-level detail
	txt("shot_type"), txt("camera"), txt("transition"), txt("lighting"), txt("props"), txt("text_overlay"),
	txt("character_motion"), txt("character_positions"), txt("voice"), {name: "elements", kind: fJSON},
}

func specMap(ss []spec) map[string]spec {
	m := map[string]spec{}
	for _, s := range ss {
		m[s.name] = s
	}
	return m
}

var contentIdx, beatIdx = specMap(contentSpecs), specMap(beatSpecs)

func colType(k fieldKind) string {
	switch k {
	case fInt:
		return "BIGINT"
	case fNum:
		return "NUMERIC"
	case fBool:
		return "BOOLEAN"
	case fTextArr:
		return "TEXT[]"
	case fDate:
		return "DATE"
	case fJSON:
		return "JSONB"
	case fImage, fVideo:
		return "BIGINT REFERENCES media_assets(id)"
	}
	return "TEXT"
}

func initContents(ctx context.Context, l *Library) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS contents (
			id BIGSERIAL PRIMARY KEY,
			content_type_id BIGINT NOT NULL REFERENCES learnings(id),
			url_key TEXT,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			archived_at TIMESTAMPTZ)`,
		`CREATE TABLE IF NOT EXISTS content_beats (
			id BIGSERIAL PRIMARY KEY,
			content_id BIGINT NOT NULL REFERENCES contents(id) ON DELETE CASCADE,
			position INT NOT NULL)`,
	}
	for _, s := range contentSpecs {
		stmts = append(stmts, fmt.Sprintf("ALTER TABLE contents ADD COLUMN IF NOT EXISTS %s %s", s.name, colType(s.kind)))
	}
	for _, s := range beatSpecs {
		stmts = append(stmts, fmt.Sprintf("ALTER TABLE content_beats ADD COLUMN IF NOT EXISTS %s %s", s.name, colType(s.kind)))
	}
	stmts = append(stmts,
		"CREATE UNIQUE INDEX IF NOT EXISTS contents_url_key ON contents (url_key) WHERE url_key IS NOT NULL",
		"CREATE INDEX IF NOT EXISTS contents_type ON contents (content_type_id)",
		"CREATE INDEX IF NOT EXISTS content_beats_content ON content_beats (content_id, position)")
	for _, s := range stmts {
		if _, err := l.pool.Exec(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

var ytID = regexp.MustCompile(`^[A-Za-z0-9_-]{6,}$`)

// urlKey gives a stable identity for a video URL so the same video is never stored twice.
func urlKey(raw string) (platform, id, key string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", "", ""
	}
	host := strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(u.Host), "www."), "m.")
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	last := parts[len(parts)-1]
	switch {
	case host == "youtu.be" && ytID.MatchString(parts[0]):
		platform, id = "youtube", parts[0]
	case strings.HasSuffix(host, "youtube.com"):
		if v := u.Query().Get("v"); v != "" {
			platform, id = "youtube", v
		} else if len(parts) >= 2 && (parts[0] == "shorts" || parts[0] == "embed" || parts[0] == "live") {
			platform, id = "youtube", parts[1]
		}
	case strings.HasSuffix(host, "facebook.com") || host == "fb.watch":
		if v := u.Query().Get("v"); v != "" {
			platform, id = "facebook", v
		} else if len(parts) >= 2 && (parts[0] == "reel" || parts[0] == "videos") {
			platform, id = "facebook", last
		} else if host == "fb.watch" {
			platform, id = "facebook", last
		}
	case strings.HasSuffix(host, "tiktok.com"):
		if len(parts) >= 3 && parts[len(parts)-2] == "video" {
			platform, id = "tiktok", last
		}
	case strings.HasSuffix(host, "instagram.com"):
		if len(parts) >= 2 && (parts[0] == "reel" || parts[0] == "p" || parts[0] == "reels") {
			platform, id = "instagram", parts[1]
		}
	}
	if id != "" {
		return platform, id, platform + ":" + id
	}
	return "", "", host + "/" + strings.Trim(u.Path, "/")
}

const maxFieldLen = 600_000

// coerce validates one JSON value against its spec. It returns the value to bind and the SQL cast to use.
func (l *Library) coerce(ctx context.Context, s spec, v any) (any, string, error) {
	if v == nil {
		return nil, "", nil
	}
	switch s.kind {
	case fText:
		str, ok := v.(string)
		if !ok {
			return nil, "", bad("%s must be a string", s.name)
		}
		str = strings.TrimSpace(str)
		if len(str) > maxFieldLen {
			return nil, "", bad("%s is too long", s.name)
		}
		if (s.name == "url" || s.name == "channel_url") && str != "" {
			if u, err := url.Parse(str); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return nil, "", bad("%s must be an http(s) URL", s.name)
			}
		}
		if len(s.enum) > 0 && str != "" {
			ok := false
			for _, e := range s.enum {
				ok = ok || e == str
			}
			if !ok {
				return nil, "", bad("%s must be one of %s", s.name, strings.Join(s.enum, ", "))
			}
		}
		return str, "", nil
	case fInt, fImage, fVideo:
		x, ok := v.(float64)
		if !ok || x != math.Trunc(x) {
			return nil, "", bad("%s must be an integer", s.name)
		}
		if s.kind == fInt {
			return int64(x), "", nil
		}
		if x == 0 {
			return nil, "", nil
		}
		want := "image"
		if s.kind == fVideo {
			want = "video"
		}
		var cnt int
		if err := l.pool.QueryRow(ctx, "SELECT count(*) FROM media_assets WHERE id = $1 AND kind = $2", int64(x), want).Scan(&cnt); err != nil {
			return nil, "", err
		}
		if cnt == 0 {
			return nil, "", bad("%s must be an existing %s asset (0 clears)", s.name, want)
		}
		return int64(x), "", nil
	case fNum:
		x, ok := v.(float64)
		if !ok || math.IsNaN(x) || math.IsInf(x, 0) {
			return nil, "", bad("%s must be a number", s.name)
		}
		return x, "", nil
	case fBool:
		x, ok := v.(bool)
		if !ok {
			return nil, "", bad("%s must be true or false", s.name)
		}
		return x, "", nil
	case fTextArr:
		arr, ok := v.([]any)
		if !ok {
			return nil, "", bad("%s must be a list of strings", s.name)
		}
		out := []string{}
		for _, e := range arr {
			str, ok := e.(string)
			if !ok {
				return nil, "", bad("%s must be a list of strings", s.name)
			}
			if str = strings.TrimSpace(str); str != "" {
				out = append(out, str)
			}
		}
		return out, "", nil
	case fDate:
		str, ok := v.(string)
		if !ok {
			return nil, "", bad("%s must be a date YYYY-MM-DD", s.name)
		}
		if str = strings.TrimSpace(str); str == "" {
			return nil, "", nil
		}
		if _, err := time.Parse("2006-01-02", str); err != nil {
			return nil, "", bad("%s must be a date YYYY-MM-DD", s.name)
		}
		return str, "::text::date", nil
	case fJSON:
		switch v.(type) {
		case map[string]any, []any:
		default:
			return nil, "", bad("%s must be a JSON object or list", s.name)
		}
		raw, _ := json.Marshal(v)
		if len(raw) > maxFieldLen {
			return nil, "", bad("%s is too large", s.name)
		}
		return string(raw), "::text::jsonb", nil
	}
	return nil, "", bad("bad field %s", s.name)
}

type bound struct {
	cols  []string
	vals  []any
	casts []string
}

func (l *Library) prepare(ctx context.Context, idx map[string]spec, in map[string]any) (bound, error) {
	var bd bound
	for k, v := range in {
		s, ok := idx[k]
		if !ok {
			return bd, bad("unknown field %q", k)
		}
		val, cast, err := l.coerce(ctx, s, v)
		if err != nil {
			return bd, err
		}
		bd.cols, bd.vals, bd.casts = append(bd.cols, k), append(bd.vals, val), append(bd.casts, cast)
	}
	return bd, nil
}

// SplitContentBody separates a flat JSON body into content fields, beats and the archive flag.
func SplitContentBody(m map[string]any) (fields map[string]any, beats *[]map[string]any, archived *bool, err error) {
	fields = map[string]any{}
	for k, v := range m {
		switch k {
		case "beats":
			arr, ok := v.([]any)
			if !ok {
				return nil, nil, nil, bad("beats must be a list of objects")
			}
			list := []map[string]any{}
			for _, e := range arr {
				o, ok := e.(map[string]any)
				if !ok {
					return nil, nil, nil, bad("beats must be a list of objects")
				}
				list = append(list, o)
			}
			beats = &list
		case "archived":
			x, ok := v.(bool)
			if !ok {
				return nil, nil, nil, bad("archived must be true or false")
			}
			archived = &x
		default:
			fields[k] = v
		}
	}
	return
}

func (l *Library) checkType(ctx context.Context, id int64) error {
	var n int
	if err := l.pool.QueryRow(ctx, "SELECT count(*) FROM learnings WHERE id = $1 AND source = 'content_type'", id).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return bad("content_type_id must be an existing content type (a learning with source content_type)")
	}
	return nil
}

// applyURL fills platform, video_ext_id and url_key from the url field and rejects duplicates.
func (l *Library) applyURL(ctx context.Context, self int64, fields map[string]any) (key any, err error) {
	raw, _ := fields["url"].(string)
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	platform, id, k := urlKey(raw)
	if k == "" {
		return nil, bad("url is not valid")
	}
	var existing int64
	var title string
	e := l.pool.QueryRow(ctx, "SELECT id, title FROM contents WHERE url_key = $1 AND id <> $2", k, self).Scan(&existing, &title)
	if e == nil {
		return nil, bad("already exists: content #%d (%s)", existing, title)
	}
	if e != pgx.ErrNoRows {
		return nil, e
	}
	if _, ok := fields["platform"]; !ok && platform != "" {
		fields["platform"] = platform
	}
	if _, ok := fields["video_ext_id"]; !ok && id != "" {
		fields["video_ext_id"] = id
	}
	return k, nil
}

func (l *Library) writeBeats(ctx context.Context, tx pgx.Tx, contentID int64, beats []map[string]any) error {
	if _, err := tx.Exec(ctx, "DELETE FROM content_beats WHERE content_id = $1", contentID); err != nil {
		return err
	}
	for i, bt := range beats {
		bd, err := l.prepare(ctx, beatIdx, bt)
		if err != nil {
			return bad("beat %d: %s", i+1, err.Error())
		}
		cols, ph, vals := []string{"content_id", "position"}, []string{"$1", "$2"}, []any{contentID, i}
		for j, c := range bd.cols {
			cols = append(cols, c)
			ph = append(ph, fmt.Sprintf("$%d%s", j+3, bd.casts[j]))
			vals = append(vals, bd.vals[j])
		}
		if _, err := tx.Exec(ctx, "INSERT INTO content_beats ("+strings.Join(cols, ",")+") VALUES ("+strings.Join(ph, ",")+")", vals...); err != nil {
			return err
		}
	}
	return nil
}

func (l *Library) AddContent(ctx context.Context, typeID int64, fields map[string]any, beats []map[string]any) (map[string]any, error) {
	if err := l.checkType(ctx, typeID); err != nil {
		return nil, err
	}
	if s, _ := fields["title"].(string); strings.TrimSpace(s) == "" {
		return nil, bad("title is required")
	}
	key, err := l.applyURL(ctx, 0, fields)
	if err != nil {
		return nil, err
	}
	bd, err := l.prepare(ctx, contentIdx, fields)
	if err != nil {
		return nil, err
	}
	cols, ph, vals := []string{"content_type_id", "url_key"}, []string{"$1", "$2"}, []any{typeID, key}
	for j, c := range bd.cols {
		cols = append(cols, c)
		ph = append(ph, fmt.Sprintf("$%d%s", j+3, bd.casts[j]))
		vals = append(vals, bd.vals[j])
	}
	tx, err := l.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	var id int64
	if err := tx.QueryRow(ctx, "INSERT INTO contents ("+strings.Join(cols, ",")+") VALUES ("+strings.Join(ph, ",")+") RETURNING id", vals...).Scan(&id); err != nil {
		return nil, err
	}
	if err := l.writeBeats(ctx, tx, id, beats); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return l.GetContent(ctx, id)
}

const contentOne = `SELECT (to_jsonb(c) - 'url_key') || jsonb_build_object(
	'archived', c.archived_at IS NOT NULL,
	'content_type_title', (SELECT title FROM learnings WHERE id = c.content_type_id),
	'beats', COALESCE((SELECT jsonb_agg((to_jsonb(b) - 'content_id') ORDER BY b.position) FROM content_beats b WHERE b.content_id = c.id), '[]'::jsonb))
	FROM contents c WHERE c.id = $1`

func (l *Library) GetContent(ctx context.Context, id int64) (map[string]any, error) {
	var raw []byte
	err := l.pool.QueryRow(ctx, contentOne, id).Scan(&raw)
	if err == pgx.ErrNoRows {
		return nil, &UserError{Msg: "content not found", NotFound: true}
	}
	if err != nil {
		return nil, err
	}
	var out map[string]any
	return out, json.Unmarshal(raw, &out)
}

// UpdateContent changes only the fields passed. beats, when given, replaces the whole list.
func (l *Library) UpdateContent(ctx context.Context, id int64, fields map[string]any, beats *[]map[string]any, archived *bool) (map[string]any, error) {
	if _, err := l.GetContent(ctx, id); err != nil {
		return nil, err
	}
	var typeID any
	if v, ok := fields["content_type_id"]; ok {
		x, isNum := v.(float64)
		if !isNum {
			return nil, bad("content_type_id must be an integer")
		}
		if err := l.checkType(ctx, int64(x)); err != nil {
			return nil, err
		}
		typeID = int64(x)
		delete(fields, "content_type_id")
	}
	if s, ok := fields["title"]; ok {
		if str, _ := s.(string); strings.TrimSpace(str) == "" {
			return nil, bad("title is required")
		}
	}
	var key any
	if _, ok := fields["url"]; ok {
		k, err := l.applyURL(ctx, id, fields)
		if err != nil {
			return nil, err
		}
		key = k
	}
	bd, err := l.prepare(ctx, contentIdx, fields)
	if err != nil {
		return nil, err
	}
	sets, vals := []string{"updated_at = now()"}, []any{id}
	add := func(col string, v any, cast string) {
		vals = append(vals, v)
		sets = append(sets, fmt.Sprintf("%s = $%d%s", col, len(vals), cast))
	}
	for j, c := range bd.cols {
		add(c, bd.vals[j], bd.casts[j])
	}
	if _, ok := fields["url"]; ok {
		add("url_key", key, "")
	}
	if typeID != nil {
		add("content_type_id", typeID, "")
	}
	if archived != nil {
		if *archived {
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
	if _, err := tx.Exec(ctx, "UPDATE contents SET "+strings.Join(sets, ", ")+" WHERE id = $1", vals...); err != nil {
		return nil, err
	}
	if beats != nil {
		if err := l.writeBeats(ctx, tx, id, *beats); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return l.GetContent(ctx, id)
}

func (l *Library) ArchiveContent(ctx context.Context, id int64) error {
	tag, err := l.pool.Exec(ctx, "UPDATE contents SET archived_at = COALESCE(archived_at, now()) WHERE id = $1", id)
	if err == nil && tag.RowsAffected() == 0 {
		return &UserError{Msg: "content not found", NotFound: true}
	}
	return err
}

// ListContents returns summaries (no transcript, notes or extra); use GetContent for everything.
func (l *Library) ListContents(ctx context.Context, typeID int64, query string, archived bool, limit, offset int) ([]map[string]any, int, error) {
	where, args := []string{"c.archived_at IS NULL"}, []any{}
	if archived {
		where[0] = "c.archived_at IS NOT NULL"
	}
	if typeID > 0 {
		args = append(args, typeID)
		where = append(where, fmt.Sprintf("c.content_type_id = $%d", len(args)))
	}
	if q := strings.TrimSpace(query); q != "" {
		args = append(args, "%"+q+"%")
		p := fmt.Sprintf("$%d", len(args))
		where = append(where, "(c.title ILIKE "+p+" OR c.channel ILIKE "+p+" OR c.premise ILIKE "+p+" OR c.hook_text ILIKE "+p+
			" OR c.transcript ILIKE "+p+" OR c.variant ILIKE "+p+" OR array_to_string(c.tags, ' ') ILIKE "+p+")")
	}
	if limit < 1 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	cond := " WHERE " + strings.Join(where, " AND ")
	var total int
	if err := l.pool.QueryRow(ctx, "SELECT count(*) FROM contents c"+cond, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	args = append(args, limit, offset)
	rows, err := l.pool.Query(ctx, `SELECT ((to_jsonb(c) - 'url_key' - 'transcript' - 'extra' - 'post_caption' - 'notes' - 'works' - 'risks') || jsonb_build_object(
		'archived', c.archived_at IS NOT NULL,
		'beat_count', (SELECT count(*) FROM content_beats b WHERE b.content_id = c.id))) FROM contents c`+cond+
		fmt.Sprintf(" ORDER BY c.id DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args)), args...)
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

// contentFieldHelp lists the accepted field names for tool descriptions.
func contentFieldHelp(ss []spec) string {
	names := make([]string, len(ss))
	for i, s := range ss {
		names[i] = s.name
		if len(s.enum) > 0 {
			names[i] += "(" + strings.Join(s.enum, "|") + ")"
		}
	}
	return strings.Join(names, ", ")
}
