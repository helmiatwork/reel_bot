package main

import (
	"context"
	"errors"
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
}

const renderCols = `id, production_id, status, error, output_path, created_at, started_at, finished_at,
	kind, part, COALESCE(batch_id, id), priority`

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
	if _, _, err := projectPath(d.dir, script); err != nil {
		return job, err
	}
	var batch *int64
	if d.parts > 0 {
		// an id no job will have: it groups the batch
		if err := tx.QueryRow(ctx, "SELECT nextval(pg_get_serial_sequence('render_jobs', 'id'))").Scan(&batch); err != nil {
			return job, err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO render_jobs (production_id, kind, part, batch_id)
			SELECT $1, 'part', p, $2 FROM unnest($3::int[]) WITH ORDINALITY AS u(p, o) ORDER BY o`, id, batch, parts); err != nil {
			return job, err
		}
	}
	rows, err := tx.Query(ctx, "INSERT INTO render_jobs (production_id, kind, batch_id) VALUES ($1, $2, $3) RETURNING "+renderCols, id, kind, batch)
	if err != nil {
		return job, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[RenderJob])
}

func (l *Library) ListRenders(ctx context.Context, limit, offset int) ([]RenderJob, error) {
	limit, offset = page(limit, offset)
	return renderJobs(l.pool.Query(ctx, "SELECT "+renderCols+" FROM render_jobs ORDER BY id DESC LIMIT $1 OFFSET $2", limit, offset))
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
