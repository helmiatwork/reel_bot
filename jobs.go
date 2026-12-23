package main

import (
	"context"
	"log"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// DownloadJob is one queued unit of work. The queue lives in Postgres, so jobs survive a restart.
// job_type download fetches a URL (then transcribes it); job_type transcribe re-runs the transcript of asset_id.
type DownloadJob struct {
	ID        int64     `json:"id"`
	JobType   string    `json:"job_type"`
	URL       string    `json:"url"`
	Kind      string    `json:"kind"`
	Title     string    `json:"title"`
	Channel   string    `json:"channel"`
	Status    string    `json:"status"` // queued, running, done, failed
	Error     string    `json:"error"`
	AssetID   *int64    `json:"asset_id"`
	CreatedAt time.Time `json:"created_at"`
	// AllowLowRes lets a video below 720p through (the default rejects it).
	AllowLowRes bool `json:"allow_low_res"`
}

const jobCols = "id, job_type, url, kind, title, channel, status, error, asset_id, created_at, allow_low_res"

func initJobs(ctx context.Context, l *Library) error {
	_, err := l.pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS download_jobs (
		id         BIGSERIAL PRIMARY KEY,
		url        TEXT NOT NULL,
		kind       TEXT NOT NULL DEFAULT 'video' CHECK (kind IN ('video','audio','image')),
		title      TEXT NOT NULL DEFAULT '',
		status     TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','done','failed')),
		error      TEXT NOT NULL DEFAULT '',
		asset_id   BIGINT,
		created_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`)
	if err != nil {
		return err
	}
	_, err = l.pool.Exec(ctx, `ALTER TABLE download_jobs
		ADD COLUMN IF NOT EXISTS job_type TEXT NOT NULL DEFAULT 'download',
		ADD COLUMN IF NOT EXISTS channel TEXT NOT NULL DEFAULT '',
		ADD COLUMN IF NOT EXISTS allow_low_res BOOLEAN NOT NULL DEFAULT false`)
	return err
}

type jobItem struct{ URL, Title, Channel string }

// enqueue inserts download jobs, skipping URLs already in the library or already queued/running.
func (l *Library) enqueue(ctx context.Context, items []jobItem, kind string, allowLowRes bool) ([]DownloadJob, error) {
	seen := map[string]bool{}
	var us, ts, cs []string
	for _, it := range items {
		if !seen[it.URL] {
			seen[it.URL] = true
			us, ts, cs = append(us, it.URL), append(ts, it.Title), append(cs, it.Channel)
		}
	}
	rows, err := l.pool.Query(ctx, `INSERT INTO download_jobs (url, kind, title, channel, allow_low_res)
		SELECT x.u, $4, x.t, x.c, $5 FROM unnest($1::text[], $2::text[], $3::text[]) AS x(u, t, c)
		WHERE NOT EXISTS (SELECT 1 FROM media_assets m WHERE m.url = x.u)
		  AND NOT EXISTS (SELECT 1 FROM download_jobs j WHERE j.url = x.u AND j.status IN ('queued','running'))
		RETURNING `+jobCols, us, ts, cs, kind, allowLowRes)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanJobs(rows)
}

// EnqueueDownloads validates and queues every URL; blank lines are skipped. Max 200 per call.
func (l *Library) EnqueueDownloads(ctx context.Context, urls []string, kind string, allowLowRes bool) ([]DownloadJob, error) {
	if kind == "" {
		kind = "video"
	}
	if kind != "video" && kind != "audio" && kind != "image" {
		return nil, bad("kind must be video, audio or image")
	}
	items := []jobItem{}
	for _, u := range urls {
		if u = strings.TrimSpace(u); u != "" {
			items = append(items, jobItem{URL: u})
		}
	}
	if len(items) == 0 || len(items) > 200 {
		return nil, bad("send 1 to 200 urls")
	}
	for _, it := range items {
		if err := checkURL(it.URL); err != nil {
			return nil, bad("%s: %v", it.URL, err)
		}
	}
	return l.enqueue(ctx, items, kind, allowLowRes)
}

// ChannelImport reports what a channel import queued.
type ChannelImport struct {
	Found   int           `json:"found"`
	Queued  int           `json:"queued"`
	Skipped int           `json:"skipped"` // already in the library or already queued
	Jobs    []DownloadJob `json:"jobs"`
}

var ytChannelPath = regexp.MustCompile(`^/(@[^/]+|channel/[^/]+|c/[^/]+|user/[^/]+)/?$`)

// ImportChannel lists a channel or playlist with yt-dlp (no download) and queues each video.
// A bare YouTube channel URL gets /videos appended so it lists uploads, not the channel tabs.
func (l *Library) ImportChannel(ctx context.Context, raw string, limit int, kind string, allowLowRes bool) (ChannelImport, error) {
	if err := checkURL(raw); err != nil {
		return ChannelImport{}, err
	}
	if kind == "" {
		kind = "video"
	}
	if kind != "video" && kind != "audio" {
		return ChannelImport{}, bad("kind must be video or audio")
	}
	all := limit < 0 // limit -1 = every video of the channel, no cap
	if limit == 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	if u, _ := url.Parse(raw); strings.Contains(u.Host, "youtube.com") && ytChannelPath.MatchString(u.Path) {
		u.Path = strings.TrimSuffix(u.Path, "/") + "/videos"
		raw = u.String()
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	args := []string{"--flat-playlist", "--no-warnings"}
	if !all {
		args = append(args, "--playlist-end", strconv.Itoa(limit))
	}
	args = append(args, "--print", "%(url)s\t%(title)s\t%(playlist_uploader,playlist_title)s", "--", raw)
	out, err := exec.CommandContext(ctx, "yt-dlp", args...).Output()
	if err != nil {
		return ChannelImport{}, bad("yt-dlp could not list this url: %v", err)
	}
	items := []jobItem{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 3 || checkURL(f[0]) != nil {
			continue
		}
		it := jobItem{URL: f[0], Title: naEmpty(f[1]), Channel: naEmpty(strings.TrimSuffix(f[2], " - Videos"))}
		items = append(items, it)
	}
	if len(items) == 0 {
		return ChannelImport{}, bad("no videos found at this url")
	}
	jobs, err := l.enqueue(ctx, items, kind, allowLowRes)
	if err != nil {
		return ChannelImport{}, err
	}
	return ChannelImport{Found: len(items), Queued: len(jobs), Skipped: len(items) - len(jobs), Jobs: jobs}, nil
}

func naEmpty(s string) string {
	if s = strings.TrimSpace(s); s == "NA" {
		return ""
	}
	return s
}

// EnqueueTranscribe queues a transcript run for an existing asset (video or audio).
func (l *Library) EnqueueTranscribe(ctx context.Context, assetID int64) (DownloadJob, error) {
	a, err := l.Get(ctx, assetID)
	if err != nil {
		return DownloadJob{}, err
	}
	if a.Kind == "image" {
		return DownloadJob{}, bad("images have no transcript")
	}
	rows, err := l.pool.Query(ctx, `INSERT INTO download_jobs (job_type, url, kind, title, asset_id)
		SELECT 'transcribe', coalesce($2, ''), $3, $4, $1
		WHERE NOT EXISTS (SELECT 1 FROM download_jobs WHERE job_type = 'transcribe' AND asset_id = $1 AND status IN ('queued','running'))
		RETURNING `+jobCols, assetID, a.URL, a.Kind, a.Title)
	if err != nil {
		return DownloadJob{}, err
	}
	defer rows.Close()
	js, err := scanJobs(rows)
	if err != nil {
		return DownloadJob{}, err
	}
	if len(js) == 0 {
		return DownloadJob{}, bad("a transcript job for this asset is already queued")
	}
	return js[0], nil
}

func (l *Library) ListDownloads(ctx context.Context) ([]DownloadJob, error) {
	rows, err := l.pool.Query(ctx, "SELECT "+jobCols+" FROM download_jobs ORDER BY id DESC LIMIT 200")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanJobs(rows)
}

// ClearFinishedDownloads removes done and failed rows from the list.
func (l *Library) ClearFinishedDownloads(ctx context.Context) error {
	_, err := l.pool.Exec(ctx, "DELETE FROM download_jobs WHERE status IN ('done','failed')")
	return err
}

// RetryFailedDownloads puts failed jobs back in the queue.
func (l *Library) RetryFailedDownloads(ctx context.Context) error {
	_, err := l.pool.Exec(ctx, "UPDATE download_jobs SET status = 'queued', error = '' WHERE status = 'failed'")
	return err
}

type rowScanner interface {
	Next() bool
	Scan(...any) error
	Err() error
}

func scanJobs(rows rowScanner) ([]DownloadJob, error) {
	out := []DownloadJob{}
	for rows.Next() {
		var j DownloadJob
		if err := rows.Scan(&j.ID, &j.JobType, &j.URL, &j.Kind, &j.Title, &j.Channel, &j.Status, &j.Error, &j.AssetID, &j.CreatedAt, &j.AllowLowRes); err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// StartDownloadWorkers runs n goroutines that claim queued jobs with FOR UPDATE SKIP LOCKED
// (safe even with several reelbot processes). Call once, from serve.
func (l *Library) StartDownloadWorkers(ctx context.Context, n int) {
	// A job still 'running' at startup belonged to a process that died: queue it again.
	if _, err := l.pool.Exec(ctx, "UPDATE download_jobs SET status = 'queued' WHERE status = 'running'"); err != nil {
		log.Printf("download workers: requeue: %v", err)
	}
	for i := 0; i < n; i++ {
		go l.downloadWorker(ctx)
	}
}

func (l *Library) downloadWorker(ctx context.Context) {
	for ctx.Err() == nil {
		var j DownloadJob
		err := l.pool.QueryRow(ctx, `UPDATE download_jobs SET status = 'running' WHERE id = (
			SELECT id FROM download_jobs WHERE status = 'queued' ORDER BY id FOR UPDATE SKIP LOCKED LIMIT 1
		) RETURNING id, job_type, url, kind, title, channel, asset_id, allow_low_res`).Scan(&j.ID, &j.JobType, &j.URL, &j.Kind, &j.Title, &j.Channel, &j.AssetID, &j.AllowLowRes)
		if err != nil { // no row (idle) or a db error: wait and poll again
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
			}
			continue
		}
		assetID, err := l.runJob(ctx, j)
		l.finishJob(ctx, j.ID, assetID, err)
		// DOWNLOAD_DELAY_SEC: pause after each job so a source does not see a burst (0 = none).
		if sec, _ := strconv.Atoi(os.Getenv("DOWNLOAD_DELAY_SEC")); sec > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(sec) * time.Second):
			}
		}
	}
}

// runJob returns the job's result: the asset id (download) and an error.
func (l *Library) runJob(ctx context.Context, j DownloadJob) (int64, error) {
	if j.JobType == "transcribe" && j.AssetID != nil {
		return *j.AssetID, l.Transcribe(ctx, *j.AssetID)
	}
	a, err := l.AddURL(ctx, j.URL, j.Title, j.Kind, j.AllowLowRes)
	if err != nil {
		return 0, err
	}
	if _, err := l.pool.Exec(ctx, `INSERT INTO video_intel (asset_id, channel) VALUES ($1, $2)
		ON CONFLICT (asset_id) DO UPDATE SET channel = EXCLUDED.channel`, a.ID, j.Channel); err != nil {
		log.Printf("job %d: intel row: %v", j.ID, err)
	}
	// A transcript failure is stored on video_intel and does not fail the download.
	if err := l.Transcribe(ctx, a.ID); err != nil {
		log.Printf("job %d: transcript of asset %d: %v", j.ID, a.ID, err)
	}
	return a.ID, nil
}

func (l *Library) finishJob(ctx context.Context, id, assetID int64, err error) {
	if err != nil {
		l.pool.Exec(ctx, "UPDATE download_jobs SET status = 'failed', error = $2 WHERE id = $1", id, err.Error())
		return
	}
	l.pool.Exec(ctx, "UPDATE download_jobs SET status = 'done', asset_id = $2 WHERE id = $1", id, assetID)
}
