package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Segment is one timed line of a transcript.
type Segment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

type EmotionScore struct {
	Name  string `json:"name"`
	Score int    `json:"score"`
}

type KeyMoment struct {
	StartSec float64 `json:"start_sec"`
	EndSec   float64 `json:"end_sec"`
	Emotion  string  `json:"emotion"`
	Note     string  `json:"note"`
}

// Intel is what reelbot knows about a video beyond the file: transcript and emotion analysis.
// Transcript and Segments are filled by GetIntel only (lists leave them out).
type Intel struct {
	AssetID          int64          `json:"asset_id"`
	Title            string         `json:"title"`
	Kind             string         `json:"kind"`
	URL              *string        `json:"url"`
	DurationSec      *int           `json:"duration_sec"`
	Channel          string         `json:"channel"`
	TranscriptStatus string         `json:"transcript_status"` // none, done, failed
	TranscriptSource string         `json:"transcript_source"` // captions or whisper
	TranscriptError  string         `json:"transcript_error"`
	Emotion          string         `json:"emotion"`
	EmotionScore     *int           `json:"emotion_score"`
	Emotions         []EmotionScore `json:"emotions"`
	KeyMoments       []KeyMoment    `json:"key_moments"`
	Analysis         string         `json:"analysis"`
	AnalyzedAt       *time.Time     `json:"analyzed_at"`
	Transcript       string         `json:"transcript,omitempty"`
	Segments         []Segment      `json:"segments,omitempty"`
}

func initIntel(ctx context.Context, l *Library) error {
	_, err := l.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS video_intel (
		asset_id          BIGINT PRIMARY KEY REFERENCES media_assets(id) ON DELETE CASCADE,
		channel           TEXT NOT NULL DEFAULT '',
		transcript        TEXT NOT NULL DEFAULT '',
		segments          JSONB NOT NULL DEFAULT '[]',
		transcript_status TEXT NOT NULL DEFAULT 'none' CHECK (transcript_status IN ('none','done','failed')),
		transcript_source TEXT NOT NULL DEFAULT '',
		transcript_error  TEXT NOT NULL DEFAULT '',
		emotion           TEXT NOT NULL DEFAULT '',
		emotion_score     SMALLINT CHECK (emotion_score BETWEEN 0 AND 100),
		emotions          JSONB NOT NULL DEFAULT '[]',
		key_moments       JSONB NOT NULL DEFAULT '[]',
		analysis          TEXT NOT NULL DEFAULT '',
		analyzed_at       TIMESTAMPTZ
	)`)
	return err
}

// ---- transcript ----

// Transcribe stores a timed transcript for a video or audio asset: the source's own captions first
// (yt-dlp), then local speech-to-text. The outcome, including a failure, is saved on video_intel.
func (l *Library) Transcribe(ctx context.Context, id int64) error {
	a, err := l.Get(ctx, id)
	if err != nil {
		return err
	}
	if a.Kind == "image" {
		return bad("images have no transcript")
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Minute)
	defer cancel()
	var segs []Segment
	source := "captions"
	if a.URL != nil {
		segs, _ = captionSegments(ctx, *a.URL)
	}
	if len(segs) == 0 {
		source = "whisper"
		segs, err = whisperSegments(ctx, filepath.Join(l.dir, a.Path))
	}
	if err == nil && len(segs) == 0 {
		err = errors.New("transcript is empty (no speech found)")
	}
	if err != nil {
		l.pool.Exec(ctx, `INSERT INTO video_intel (asset_id, transcript_status, transcript_error) VALUES ($1, 'failed', $2)
			ON CONFLICT (asset_id) DO UPDATE SET transcript_status = 'failed', transcript_error = EXCLUDED.transcript_error`, id, err.Error())
		return err
	}
	texts := make([]string, len(segs))
	for i, s := range segs {
		texts[i] = s.Text
	}
	js, _ := json.Marshal(segs)
	_, err = l.pool.Exec(ctx, `INSERT INTO video_intel (asset_id, transcript, segments, transcript_status, transcript_source)
		VALUES ($1, $2, $3::jsonb, 'done', $4)
		ON CONFLICT (asset_id) DO UPDATE SET transcript = EXCLUDED.transcript, segments = EXCLUDED.segments,
			transcript_status = 'done', transcript_source = EXCLUDED.transcript_source, transcript_error = ''`,
		id, strings.Join(texts, " "), string(js), source)
	return err
}

// captionSegments downloads the source's subtitles as json3 (id first, then en) and parses them.
func captionSegments(ctx context.Context, srcURL string) ([]Segment, error) {
	tmp, err := os.MkdirTemp("", "reelbot-sub-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	// yt-dlp exits non-zero when one language is rate limited; files that did arrive are still usable.
	exec.CommandContext(ctx, "yt-dlp", "--skip-download", "--write-subs", "--write-auto-subs", "--sub-langs", "id.*,en.*",
		"--sub-format", "json3", "--no-warnings", "-o", filepath.Join(tmp, "%(id)s"), "--", srcURL).Run()
	files, _ := filepath.Glob(filepath.Join(tmp, "*.json3"))
	sort.Strings(files)
	pick := ""
	for _, lang := range []string{".id", ".en"} {
		for _, f := range files {
			if pick == "" && strings.Contains(filepath.Base(f), lang) {
				pick = f
			}
		}
	}
	if pick == "" {
		return nil, errors.New("no captions")
	}
	raw, err := os.ReadFile(pick)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Events []struct {
			Start int64 `json:"tStartMs"`
			Dur   int64 `json:"dDurationMs"`
			Segs  []struct {
				Text string `json:"utf8"`
			} `json:"segs"`
		} `json:"events"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	var out []Segment
	for _, e := range doc.Events {
		var b strings.Builder
		for _, s := range e.Segs {
			b.WriteString(s.Text)
		}
		if t := strings.Join(strings.Fields(b.String()), " "); t != "" {
			out = append(out, Segment{float64(e.Start) / 1000, float64(e.Start+e.Dur) / 1000, t})
		}
	}
	out = mergeSegments(out)
	return out, nil
}

// mergeSegments joins caption pieces into sentence-sized segments. A buffer flushes at 15 words, at
// a . ? ! or , end, or before a gap over 1.5 s. A bracketed cue such as [musik] is always its own segment.
func mergeSegments(in []Segment) []Segment {
	var out []Segment
	var buf Segment
	words := 0
	flush := func() {
		if words > 0 {
			out = append(out, buf)
		}
		buf, words = Segment{}, 0
	}
	for i, s := range in {
		if len(strings.Fields(s.Text)) == 0 {
			continue
		}
		if strings.HasPrefix(s.Text, "[") && strings.HasSuffix(s.Text, "]") {
			flush()
			out = append(out, s)
			continue
		}
		if words == 0 {
			buf = s
		} else {
			buf.Text += " " + s.Text
			buf.End = s.End
		}
		words += len(strings.Fields(s.Text))
		last := buf.Text[len(buf.Text)-1:]
		if words >= 15 || strings.Contains(".?!,", last) || (i+1 < len(in) && in[i+1].Start-buf.End > 1.5) {
			flush()
		}
	}
	flush()
	return out
}

// whisperSegments runs speech-to-text on the file. WHISPER_MODEL (a ggml model path) selects whisper-cli;
// without it the python `whisper` CLI (model WHISPER_PY_MODEL, default base) is used when installed.
func whisperSegments(ctx context.Context, file string) ([]Segment, error) {
	tmp, err := os.MkdirTemp("", "reelbot-asr-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	wav := filepath.Join(tmp, "a.wav")
	if out, err := exec.CommandContext(ctx, "ffmpeg", "-y", "-i", file, "-vn", "-ar", "16000", "-ac", "1", wav).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("ffmpeg failed: %s", lastLine(out))
	}
	if model := os.Getenv("WHISPER_MODEL"); model != "" {
		if out, err := exec.CommandContext(ctx, "whisper-cli", "-m", model, "-f", wav, "-oj", "-of", filepath.Join(tmp, "out"), "-np").CombinedOutput(); err != nil {
			return nil, fmt.Errorf("whisper-cli failed: %s", lastLine(out))
		}
		raw, err := os.ReadFile(filepath.Join(tmp, "out.json"))
		if err != nil {
			return nil, err
		}
		var doc struct {
			T []struct {
				Off  struct{ From, To int64 } `json:"offsets"`
				Text string                   `json:"text"`
			} `json:"transcription"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, err
		}
		var out []Segment
		for _, s := range doc.T {
			if t := strings.TrimSpace(s.Text); t != "" {
				out = append(out, Segment{float64(s.Off.From) / 1000, float64(s.Off.To) / 1000, t})
			}
		}
		return out, nil
	}
	if _, err := exec.LookPath("whisper"); err != nil {
		return nil, errors.New("no captions and no speech-to-text: set WHISPER_MODEL to a ggml model for whisper-cli, or install python whisper")
	}
	model := os.Getenv("WHISPER_PY_MODEL")
	if model == "" {
		model = "base"
	}
	if out, err := exec.CommandContext(ctx, "whisper", wav, "--model", model, "--output_format", "json", "--output_dir", tmp, "--fp16", "False", "--verbose", "False").CombinedOutput(); err != nil {
		return nil, fmt.Errorf("whisper failed: %s", lastLine(out))
	}
	raw, err := os.ReadFile(filepath.Join(tmp, "a.json"))
	if err != nil {
		return nil, err
	}
	var doc struct {
		Segments []Segment `json:"segments"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	var out []Segment
	for _, s := range doc.Segments {
		if s.Text = strings.TrimSpace(s.Text); s.Text != "" {
			out = append(out, s)
		}
	}
	return out, nil
}

func lastLine(b []byte) string {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return lines[len(lines)-1]
}

// ExportTranscript renders the stored transcript as txt (one timed line per segment), srt or json.
func (l *Library) ExportTranscript(ctx context.Context, id int64, format string) (body, contentType, ext string, err error) {
	in, err := l.GetIntel(ctx, id)
	if err != nil {
		return "", "", "", err
	}
	if in.TranscriptStatus != "done" {
		return "", "", "", bad("no transcript yet (status %s)", in.TranscriptStatus)
	}
	segs := in.Segments
	var b strings.Builder
	switch format {
	case "", "txt":
		for _, s := range segs {
			fmt.Fprintf(&b, "[%s] %s\n", clock(s.Start, '.'), s.Text)
		}
		return b.String(), "text/plain; charset=utf-8", "txt", nil
	case "srt":
		for i, s := range segs {
			fmt.Fprintf(&b, "%d\n%s --> %s\n%s\n\n", i+1, clock(s.Start, ','), clock(s.End, ','), s.Text)
		}
		return b.String(), "application/x-subrip; charset=utf-8", "srt", nil
	case "json":
		js, _ := json.MarshalIndent(map[string]any{"asset_id": id, "title": in.Title, "channel": in.Channel, "source": in.TranscriptSource, "segments": segs}, "", "  ")
		return string(js), "application/json", "json", nil
	}
	return "", "", "", bad("format must be txt, srt or json")
}

func clock(sec float64, msSep byte) string {
	ms := int64(sec*1000 + 0.5)
	return fmt.Sprintf("%02d:%02d:%02d%c%03d", ms/3600000, ms/60000%60, ms/1000%60, msSep, ms%1000)
}

// ---- read ----

const intelSelect = `SELECT m.id, m.title, m.kind, m.url, m.duration_sec,
	coalesce(i.channel,''), coalesce(i.transcript_status,'none'), coalesce(i.transcript_source,''), coalesce(i.transcript_error,''),
	coalesce(i.emotion,''), i.emotion_score, coalesce(i.emotions,'[]'::jsonb), coalesce(i.key_moments,'[]'::jsonb), coalesce(i.analysis,''), i.analyzed_at`

func scanIntel(row pgx.Row, extra ...any) (Intel, error) {
	var v Intel
	err := row.Scan(append([]any{&v.AssetID, &v.Title, &v.Kind, &v.URL, &v.DurationSec, &v.Channel, &v.TranscriptStatus, &v.TranscriptSource,
		&v.TranscriptError, &v.Emotion, &v.EmotionScore, &v.Emotions, &v.KeyMoments, &v.Analysis, &v.AnalyzedAt}, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, &UserError{Msg: "asset not found", NotFound: true}
	}
	return v, err
}

// GetIntel returns one asset's intel including the full transcript and segments.
func (l *Library) GetIntel(ctx context.Context, id int64) (Intel, error) {
	var tr string
	var segs []Segment
	v, err := scanIntel(l.pool.QueryRow(ctx, intelSelect+`, coalesce(i.transcript,''), coalesce(i.segments,'[]'::jsonb)
		FROM media_assets m LEFT JOIN video_intel i ON i.asset_id = m.id WHERE m.id = $1`, id), &tr, &segs)
	v.Transcript, v.Segments = tr, segs
	return v, err
}

// IntelFilter selects videos for ListIntel. Emotion matches the primary emotion or any scored one.
type IntelFilter struct {
	Query, Emotion, Analyzed, Transcript string // Analyzed: yes|no|""; Transcript: none|done|failed|""
	MinScore                             int
	Limit, Offset                        int
}

func (l *Library) ListIntel(ctx context.Context, f IntelFilter) ([]Intel, int, error) {
	where, args := []string{"m.archived_at IS NULL", "m.kind IN ('video','audio')"}, []any{}
	arg := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	if e := strings.ToLower(strings.TrimSpace(f.Emotion)); e != "" {
		p := arg(e)
		where = append(where, fmt.Sprintf("(i.emotion = %s OR i.emotions @> jsonb_build_array(jsonb_build_object('name', %s::text)))", p, p))
	}
	if f.MinScore > 0 {
		where = append(where, "i.emotion_score >= "+arg(f.MinScore))
	}
	switch f.Analyzed {
	case "yes":
		where = append(where, "i.analyzed_at IS NOT NULL")
	case "no":
		where = append(where, "i.analyzed_at IS NULL")
	case "":
	default:
		return nil, 0, bad("analyzed must be yes or no")
	}
	switch f.Transcript {
	case "":
	case "none", "done", "failed":
		where = append(where, "coalesce(i.transcript_status,'none') = "+arg(f.Transcript))
	default:
		return nil, 0, bad("transcript must be none, done or failed")
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		p := arg("%" + q + "%")
		where = append(where, fmt.Sprintf("(m.title ILIKE %[1]s OR i.channel ILIKE %[1]s OR i.transcript ILIKE %[1]s OR i.analysis ILIKE %[1]s)", p))
	}
	if f.Limit < 1 || f.Limit > 200 {
		f.Limit = 50
	}
	if f.Offset < 0 {
		f.Offset = 0
	}
	from := " FROM media_assets m LEFT JOIN video_intel i ON i.asset_id = m.id WHERE " + strings.Join(where, " AND ")
	var total int
	if err := l.pool.QueryRow(ctx, "SELECT count(*)"+from, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := l.pool.Query(ctx, intelSelect+from+fmt.Sprintf(" ORDER BY i.emotion_score DESC NULLS LAST, m.id DESC LIMIT %s OFFSET %s", arg(f.Limit), arg(f.Offset)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Intel{}
	for rows.Next() {
		v, err := scanIntel(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, v)
	}
	return out, total, rows.Err()
}

// ---- analysis (written by the agent through MCP) ----

type AnalysisInput struct {
	Emotion    string         `json:"emotion" jsonschema:"the single dominant emotion, one lowercase word, e.g. awe, humor, fear, anger, sadness, joy, surprise, curiosity, nostalgia, empathy, inspiration, tension"`
	Score      int            `json:"score" jsonschema:"0-100: how strongly the video pulls that emotion in a viewer (0 flat, 100 overwhelming)"`
	Emotions   []EmotionScore `json:"emotions,omitempty" jsonschema:"other emotions present, max 10, each with a 0-100 score"`
	KeyMoments []KeyMoment    `json:"key_moments,omitempty" jsonschema:"max 30 moments where the emotion peaks, with start_sec and end_sec taken from the transcript segments"`
	Analysis   string         `json:"analysis,omitempty" jsonschema:"plain text, max 4000 chars: why it works, hook, story turn, what to copy structurally (never the footage itself)"`
}

func cleanEmotion(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || len(s) > 40 {
		return "", bad("emotion names must be 1 to 40 characters")
	}
	return s, nil
}

// SaveAnalysis stores the emotion analysis of an asset, replacing any earlier one.
func (l *Library) SaveAnalysis(ctx context.Context, id int64, in AnalysisInput) (Intel, error) {
	if _, err := l.Get(ctx, id); err != nil {
		return Intel{}, err
	}
	var err error
	if in.Emotion, err = cleanEmotion(in.Emotion); err != nil {
		return Intel{}, err
	}
	if in.Score < 0 || in.Score > 100 {
		return Intel{}, bad("score must be 0 to 100")
	}
	if len(in.Emotions) > 10 || len(in.KeyMoments) > 30 || len(in.Analysis) > 4000 {
		return Intel{}, bad("too many emotions (max 10) or key moments (max 30), or analysis over 4000 chars")
	}
	if in.Emotions == nil {
		in.Emotions = []EmotionScore{}
	}
	if in.KeyMoments == nil {
		in.KeyMoments = []KeyMoment{}
	}
	for i := range in.Emotions {
		if in.Emotions[i].Name, err = cleanEmotion(in.Emotions[i].Name); err != nil {
			return Intel{}, err
		}
		if in.Emotions[i].Score < 0 || in.Emotions[i].Score > 100 {
			return Intel{}, bad("emotion scores must be 0 to 100")
		}
	}
	for i, m := range in.KeyMoments {
		if m.StartSec < 0 || m.EndSec < m.StartSec || len(m.Note) > 300 {
			return Intel{}, bad("key moment %d: need 0 <= start_sec <= end_sec and a note under 300 chars", i+1)
		}
		if in.KeyMoments[i].Emotion, err = cleanEmotion(m.Emotion); err != nil {
			return Intel{}, err
		}
	}
	em, _ := json.Marshal(in.Emotions)
	km, _ := json.Marshal(in.KeyMoments)
	_, err = l.pool.Exec(ctx, `INSERT INTO video_intel (asset_id, emotion, emotion_score, emotions, key_moments, analysis, analyzed_at)
		VALUES ($1, $2, $3, $4::jsonb, $5::jsonb, $6, now())
		ON CONFLICT (asset_id) DO UPDATE SET emotion = EXCLUDED.emotion, emotion_score = EXCLUDED.emotion_score,
			emotions = EXCLUDED.emotions, key_moments = EXCLUDED.key_moments, analysis = EXCLUDED.analysis, analyzed_at = now()`,
		id, in.Emotion, in.Score, string(em), string(km), strings.TrimSpace(in.Analysis))
	if err != nil {
		return Intel{}, err
	}
	return l.GetIntel(ctx, id)
}
