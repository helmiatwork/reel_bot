package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// What users and agents do to the render queue. The worker is in render.go.

type RenderJob struct {
	ID           int64      `json:"id"`
	ProductionID int64      `json:"production_id"`
	Status       string     `json:"status"`
	Error        string     `json:"error"`
	OutputPath   string     `json:"output_path"`
	CreatedAt    time.Time  `json:"created_at"`
	StartedAt    *time.Time `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at"`
	Kind         string     `json:"kind" jsonschema:"full, part or merge"`
	Part         int        `json:"part" jsonschema:"part number; 0 for full and merge"`
	BatchID      int64      `json:"batch_id" jsonschema:"jobs queued together share it"`
	Priority     int        `json:"priority" jsonschema:"queued jobs run by priority (high first), then id"`
	// CancelRequested is a running job the worker has been asked to kill.
	CancelRequested bool     `json:"cancel_requested"`
	Title           string   `json:"title" jsonschema:"title of the production"`
	DurationSeconds *float64 `json:"duration_seconds" jsonschema:"from start to finish, or to now while running"`
}

const renderCols = `id, production_id, status, error, output_path, created_at, started_at, finished_at,
	kind, part, COALESCE(batch_id, id), priority, cancel_requested,
	(SELECT title FROM productions p WHERE p.id = render_jobs.production_id),
	EXTRACT(EPOCH FROM COALESCE(finished_at, CASE WHEN status = 'running' THEN now() END) - started_at)::float8`

func renderJobs(rows pgx.Rows, err error) ([]RenderJob, error) {
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[RenderJob])
}

// EnqueueRender queues a render of an approved production (or of one already rendered or failed: any
// content edit since the approval would have reset it to draft). With part_count 0 that is one job.
// Otherwise it is a batch of the given parts (none: all of them) and one merge; the merge job is returned.
func (l *Library) EnqueueRender(ctx context.Context, id int64, parts ...int) (RenderJob, error) {
	var job RenderJob
	err := l.withLocked(ctx, id, func(tx pgx.Tx, d draft) (err error) {
		if d.parts == 0 {
			if len(parts) > 0 {
				return bad("production %d is not rendered in parts (part_count is 0)", id)
			}
		} else if len(parts) == 0 {
			for p := 1; p <= d.parts; p++ {
				parts = append(parts, p)
			}
		}
		parts = slices.Clone(parts)
		slices.Sort(parts)
		for i, p := range parts {
			if p < 1 || p > d.parts {
				return bad("part %d is out of range 1 to %d", p, d.parts)
			}
			if i > 0 && parts[i-1] == p {
				return bad("part %d is listed twice", p)
			}
		}
		job, err = queue(ctx, tx, id, d, parts)
		return err
	})
	return job, err
}

// queue checks that the production may render, then inserts one full job (part_count 0), or a part job
// per entry of parts and one merge job. The caller holds the production lock and has seen no active job.
func queue(ctx context.Context, tx pgx.Tx, id int64, d draft, parts []int) (RenderJob, error) {
	var job RenderJob
	if d.archived || (d.status != "approved" && d.status != "rendered" && d.status != "failed") {
		return job, bad("cannot render: the user has to approve this production first (status %s, archived: %v)", d.status, d.archived)
	}
	script, kind := "full.sh", "full"
	if d.parts > 0 {
		script, kind = "part.sh", "merge"
	}
	root, dir, err := projectPath(d.dir, script)
	if err != nil {
		return job, err
	}
	if d.parts > 0 {
		if err := ownFolder(ctx, tx, id, root, dir); err != nil {
			return job, err
		}
	}
	var batch *int64
	if d.parts > 0 {
		// an id no job will have: it groups the batch
		if err := tx.QueryRow(ctx, "SELECT nextval(pg_get_serial_sequence('render_jobs', 'id'))").Scan(&batch); err != nil {
			return job, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO render_jobs (production_id, kind, part, batch_id, part_count)
			SELECT $1, 'part', p, $2, $4 FROM unnest($3::int[]) WITH ORDINALITY AS u(p, o) ORDER BY o`, id, batch, parts, d.parts); err != nil {
			return job, err
		}
	}
	rows, err := tx.Query(ctx, "INSERT INTO render_jobs (production_id, kind, batch_id) VALUES ($1, $2, $3) RETURNING "+renderCols, id, kind, batch)
	if err != nil {
		return job, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[RenderJob])
}

// ownFolder refuses a folder another production renders parts into: both would write parts/NN.mp4.
// Folders are compared as files, so a link or another spelling of the name counts.
func ownFolder(ctx context.Context, tx pgx.Tx, id int64, root, dir string) error {
	mine, err := os.Stat(dir)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, "SELECT id, project_dir FROM productions WHERE id <> $1 AND part_count > 0 AND archived_at IS NULL AND project_dir <> '' ORDER BY id", id)
	if err != nil {
		return err
	}
	var other int64
	var name string
	_, err = pgx.ForEachRow(rows, []any{&other, &name}, func() error {
		if info, err := os.Stat(filepath.Join(root, name)); err == nil && os.SameFile(mine, info) {
			return bad("production %d renders parts into the same folder %s: give each its own project_dir, or archive one", other, name)
		}
		return nil
	})
	return err
}

// RenderFilter narrows ListRenders; zero values mean all.
type RenderFilter struct {
	Status     string
	Production int64
}

// ListRenders is newest first; status "queued" lists in the order the jobs will run.
func (l *Library) ListRenders(ctx context.Context, limit, offset int, filter ...RenderFilter) ([]RenderJob, error) {
	limit, offset = page(limit, offset)
	var by RenderFilter
	if len(filter) > 0 {
		by = filter[0]
	}
	order := "id DESC"
	switch by.Status {
	case "queued":
		order = "priority DESC, id"
	case "", "running", "done", "failed", "cancelled":
	default:
		return nil, bad("status must be queued, running, done, failed or cancelled")
	}
	if by.Production < 0 {
		return nil, bad("invalid production_id")
	}
	return renderJobs(l.pool.Query(ctx, "SELECT "+renderCols+` FROM render_jobs
		WHERE ($3 = '' OR status = $3) AND ($4::bigint = 0 OR production_id = $4) ORDER BY `+order+" LIMIT $1 OFFSET $2",
		limit, offset, by.Status, by.Production))
}

var errRenderNotFound = &UserError{Msg: "render job not found", NotFound: true}

// productionOf is the production of a job; it never changes.
func (l *Library) productionOf(ctx context.Context, job int64) (id int64, err error) {
	err = l.pool.QueryRow(ctx, "SELECT production_id FROM render_jobs WHERE id = $1", job).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errRenderNotFound
	}
	return
}

// withJob runs fn holding the job's production lock and row, and returns the job as fn left it.
func (l *Library) withJob(ctx context.Context, id int64, fn func(tx pgx.Tx, j *claimed, status string) error) (RenderJob, error) {
	var out RenderJob
	production, err := l.productionOf(ctx, id)
	if err != nil {
		return out, err
	}
	err = pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT 1 FROM productions WHERE id = $1 FOR UPDATE", production); err != nil {
			return err
		}
		j := &claimed{id: id, production: production}
		var status string
		if err := tx.QueryRow(ctx, "SELECT status, COALESCE(batch_id, id), kind, part FROM render_jobs WHERE id = $1 FOR UPDATE",
			id).Scan(&status, &j.batch, &j.kind, &j.part); err != nil {
			return err
		}
		if err := fn(tx, j, status); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "SELECT "+renderCols+" FROM render_jobs WHERE id = $1", id)
		if err != nil {
			return err
		}
		out, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[RenderJob])
		return err
	})
	return out, err
}

// cancelJob ends a queued job now; a running one is flagged and the worker kills it within a beat.
func cancelJob(ctx context.Context, tx pgx.Tx, j *claimed, status string) error {
	switch status {
	case "queued":
		return endJob(ctx, tx, j, "cancelled", byUser, "")
	case "running":
		if _, err := tx.Exec(ctx, "UPDATE render_jobs SET cancel_requested = true WHERE id = $1", j.id); err != nil {
			return err
		}
		return cancelMerge(ctx, tx, j, "cancelled")
	}
	return bad("render job %d is already %s", j.id, status)
}

// CancelRender cancels a queued or running job; a part takes its batch's merge with it.
func (l *Library) CancelRender(ctx context.Context, id int64) (RenderJob, error) {
	return l.withJob(ctx, id, func(tx pgx.Tx, j *claimed, status string) error { return cancelJob(ctx, tx, j, status) })
}

// CancelProductionRenders cancels every queued or running job of a production and returns them.
func (l *Library) CancelProductionRenders(ctx context.Context, id int64) ([]RenderJob, error) {
	out := []RenderJob{}
	err := pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "SELECT 1 FROM productions WHERE id = $1 FOR UPDATE", id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errProductionNotFound
		}
		// the merge first, so that it is recorded as cancelled by the user and not by its parts
		active, err := renderJobs(tx.Query(ctx, "SELECT "+renderCols+` FROM render_jobs
			WHERE production_id = $1 AND status IN ('queued','running') ORDER BY kind <> 'merge', id`, id))
		if err != nil {
			return err
		}
		ids := []int64{}
		for _, a := range active {
			ids = append(ids, a.ID)
			if err := cancelJob(ctx, tx, &claimed{id: a.ID, production: id, batch: a.BatchID, kind: a.Kind, part: a.Part}, a.Status); err != nil {
				return err
			}
		}
		out, err = renderJobs(tx.Query(ctx, "SELECT "+renderCols+" FROM render_jobs WHERE id = ANY($1) ORDER BY id", ids))
		return err
	})
	return out, err
}

// RetryRender queues a failed or cancelled job again, under the same conditions as EnqueueRender.
// Retrying a part or a merge queues every part that is not ready (for a part job, also its own part)
// and one merge; the returned job is the last of the new batch.
func (l *Library) RetryRender(ctx context.Context, id int64) (RenderJob, error) {
	var out RenderJob
	production, err := l.productionOf(ctx, id)
	if err != nil {
		return out, err
	}
	err = l.withLocked(ctx, production, func(tx pgx.Tx, d draft) (err error) {
		var status, kind string
		var part int
		if err := tx.QueryRow(ctx, "SELECT status, kind, part FROM render_jobs WHERE id = $1", id).Scan(&status, &kind, &part); err != nil {
			return err
		}
		if status != "failed" && status != "cancelled" {
			return bad("only a failed or cancelled render can be retried (job %d is %s)", id, status)
		}
		if (kind == "full") != (d.parts == 0) || part > d.parts {
			return bad("job %d no longer fits the production's part_count (%d); queue a new render", id, d.parts)
		}
		var parts []int
		if d.parts > 0 {
			root, dir, err := projectPath(d.dir, "part.sh")
			if err != nil {
				return err
			}
			folder, err := partsDir(root, dir)
			if err != nil {
				return err
			}
			_, problems, err := readyParts(ctx, tx, production, d.parts, root, folder)
			if err != nil {
				return err
			}
			for n := 1; n <= d.parts; n++ {
				if problems[n] != "" || (kind == "part" && n == part) {
					parts = append(parts, n)
				}
			}
		}
		out, err = queue(ctx, tx, production, d, parts)
		return err
	})
	return out, err
}

// MoveRenderTop puts the queued jobs of a job's whole batch before every other queued job.
func (l *Library) MoveRenderTop(ctx context.Context, id int64) (RenderJob, error) {
	return l.withJob(ctx, id, func(tx pgx.Tx, j *claimed, status string) error {
		if status != "queued" {
			return bad("only a queued render can be moved (job %d is %s)", id, status)
		}
		_, err := tx.Exec(ctx, `UPDATE render_jobs SET priority = (SELECT COALESCE(max(priority), 0) + 1 FROM render_jobs
				WHERE status = 'queued' AND COALESCE(batch_id, id) <> $1)
			WHERE COALESCE(batch_id, id) = $1 AND status = 'queued'`, j.batch)
		return err
	})
}

// VideoPath is the stored output of a production, only if it is still a file inside PRODUCTIONS_DIR.
func (l *Library) VideoPath(ctx context.Context, id int64) (string, error) {
	var out string
	err := l.pool.QueryRow(ctx, "SELECT output_path FROM productions WHERE id = $1", id).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errProductionNotFound
	}
	if err != nil {
		return "", err
	}
	return videoFile(out, "no video for this production")
}

// RenderVideoPath is the video of a done job. A part's file is shared by its renders, so it is served
// only for the latest done one.
func (l *Library) RenderVideoPath(ctx context.Context, id int64) (string, error) {
	var out string
	err := l.pool.QueryRow(ctx, `SELECT output_path FROM render_jobs j WHERE id = $1 AND status = 'done'
		AND (kind <> 'part' OR id = (SELECT max(id) FROM render_jobs
			WHERE production_id = j.production_id AND kind = 'part' AND part = j.part AND status = 'done'))`, id).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", &UserError{Msg: "no video for this render job", NotFound: true}
	}
	if err != nil {
		return "", err
	}
	return videoFile(out, "no video for this render job")
}

// videoFile resolves a stored path, only to an .mp4 file inside PRODUCTIONS_DIR.
func videoFile(path, missing string) (string, error) {
	root, err := renderRoot()
	if err != nil {
		return "", err
	}
	real, info, err := confined(root, path)
	if path == "" || err != nil || !info.Mode().IsRegular() || filepath.Ext(real) != ".mp4" {
		return "", &UserError{Msg: missing, NotFound: true}
	}
	return real, nil
}
