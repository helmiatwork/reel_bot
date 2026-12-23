package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
)

// The render queue: approved productions are built one at a time by PRODUCTIONS_DIR/<project_dir>/full.sh,
// called with one argument <name>, which writes <name>.mp4 next to itself.
//
// Single run: the worker holds a session advisory lock on its own connection for as long as it lives,
// and only the holder claims jobs, so one job runs even with several server processes. Postgres drops
// the lock when the holder dies, so a 'running' job seen by a new holder belongs to nobody and is requeued.
// A holder that loses that connection kills its render.
//
// A SIGKILLed server cannot kill its script, so each render also holds a flock on
// PRODUCTIONS_DIR/.render.lock that the script inherits (as fd 3). No job is claimed while it is
// held: it stays queued until every process of the old render has ended or closed that fd.
const renderLockKey int64 = 0x7265656c626f74 // "reelbot"

// Variables so tests can shorten them.
var (
	renderPoll        = 2 * time.Second
	renderBeat        = time.Second      // how often the lock connection is checked during a render
	renderPingTimeout = 15 * time.Second // generous: a busy database is not a lost lock
	renderTimeout     = time.Hour
)

const renderTail = 4096

type RenderJob struct {
	ID           int64      `json:"id"`
	ProductionID int64      `json:"production_id"`
	Status       string     `json:"status"`
	Error        string     `json:"error"`
	OutputPath   string     `json:"output_path"`
	CreatedAt    time.Time  `json:"created_at"`
	StartedAt    *time.Time `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at"`
}

const renderCols = "id, production_id, status, error, output_path, created_at, started_at, finished_at"

func renderRoot() (string, error) {
	dir := os.Getenv("PRODUCTIONS_DIR")
	if dir == "" {
		return "", bad("PRODUCTIONS_DIR is not set: add it to .env to render")
	}
	abs, err := filepath.Abs(dir)
	if err == nil {
		abs, err = filepath.EvalSymlinks(abs)
	}
	if err != nil {
		return "", bad("PRODUCTIONS_DIR cannot be read: %v", err)
	}
	return abs, nil
}

// confined resolves symlinks and requires the result to be strictly below root.
func confined(root, path string) (string, fs.FileInfo, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, bad("%s does not exist", path)
	}
	if rel, err := filepath.Rel(root, real); err != nil || rel == "." || !filepath.IsLocal(rel) {
		return "", nil, bad("%s is outside PRODUCTIONS_DIR", path)
	}
	info, err := os.Stat(real)
	return real, info, err
}

// projectPath returns the resolved folder of a project after checking it and its full.sh.
func projectPath(name string) (root, dir string, err error) {
	if !projectDirRe.MatchString(name) {
		return "", "", bad("set project_dir to a folder under PRODUCTIONS_DIR first")
	}
	if root, err = renderRoot(); err != nil {
		return
	}
	dir, info, err := confined(root, filepath.Join(root, name))
	if err != nil {
		return
	}
	if !info.IsDir() {
		return root, dir, bad("project_dir %s is not a folder", name)
	}
	_, info, err = confined(root, filepath.Join(dir, "full.sh"))
	if err == nil && (!info.Mode().IsRegular() || info.Mode()&0o111 == 0) {
		err = bad("%s/full.sh must be an executable file", name)
	}
	return
}

// EnqueueRender queues one render of an approved production (or of one already rendered or failed:
// any content edit since the approval would have reset it to draft).
func (l *Library) EnqueueRender(ctx context.Context, id int64) (RenderJob, error) {
	var job RenderJob
	err := l.withLocked(ctx, id, func(tx pgx.Tx, d draft) error {
		if d.archived || (d.status != "approved" && d.status != "rendered" && d.status != "failed") {
			return bad("cannot render: the user has to approve this production first (status %s, archived: %v)", d.status, d.archived)
		}
		if _, _, err := projectPath(d.dir); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, "INSERT INTO render_jobs (production_id) VALUES ($1) RETURNING "+renderCols, id)
		if err != nil {
			return err
		}
		job, err = pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[RenderJob])
		return err
	})
	return job, err
}

func (l *Library) ListRenders(ctx context.Context, limit, offset int) ([]RenderJob, error) {
	limit, offset = page(limit, offset)
	return collect[RenderJob](ctx, l, "SELECT "+renderCols+" FROM render_jobs ORDER BY id DESC LIMIT $1 OFFSET $2", limit, offset)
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
	root, err := renderRoot()
	if err != nil {
		return "", err
	}
	real, info, err := confined(root, out)
	if out == "" || err != nil || !info.Mode().IsRegular() || filepath.Ext(real) != ".mp4" {
		return "", &UserError{Msg: "no video for this production", NotFound: true}
	}
	return real, nil
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// StartRenderWorker renders queued jobs until ctx ends; the channel closes once the running
// render, if any, has been killed. Call once, from serve.
func (l *Library) StartRenderWorker(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			if err := l.renderSession(ctx); err != nil && ctx.Err() == nil {
				log.Printf("render worker: %v", err)
			}
			pause(ctx, renderPoll)
		}
	}()
	return done
}

// lockRenderFile takes the render flock without waiting; busy means an earlier script still runs.
// Closing the file releases it, once the script's copies are closed too. Without a usable
// PRODUCTIONS_DIR there is nothing to lock: the job is claimed and fails with that reason.
func lockRenderFile() (f *os.File, busy bool, err error) {
	root, err := renderRoot()
	if err != nil {
		return nil, false, nil
	}
	f, err = os.OpenFile(filepath.Join(root, ".render.lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, true, nil
		}
		return nil, false, err
	}
	return f, false, nil
}

// renderSession returns at once while another process holds the lock; otherwise it works until
// ctx ends or the database fails.
func (l *Library) renderSession(ctx context.Context) error {
	pooled, err := l.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	var locked bool
	if err := pooled.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", renderLockKey).Scan(&locked); err != nil || !locked {
		pooled.Release()
		return err
	}
	conn := pooled.Hijack() // closing it releases the lock; it never goes back to the pool
	defer conn.Close(context.Background())

	var orphans bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM render_jobs WHERE status = 'running')").Scan(&orphans); err != nil {
		return err
	}
	if orphans {
		// A previous holder that only lost its connection needs this long to notice and kill its render.
		pause(ctx, renderBeat+renderPingTimeout)
		if _, err := conn.Exec(ctx, "UPDATE render_jobs SET status = 'queued', started_at = NULL WHERE status = 'running'"); err != nil {
			return err
		}
	}
	for ctx.Err() == nil {
		worked, err := renderNext(ctx, conn)
		if err != nil {
			return err
		}
		if !worked {
			pause(ctx, renderPoll)
		}
	}
	return nil
}

// renderNext runs the oldest queued job, if there is one and no earlier script is still alive.
func renderNext(ctx context.Context, conn *pgx.Conn) (bool, error) {
	lock, busy, err := lockRenderFile()
	if err != nil || busy {
		return false, err
	}
	defer lock.Close() // a nil *os.File is fine to close
	var jobID int64
	var name string
	err = conn.QueryRow(ctx, `WITH j AS (
			UPDATE render_jobs SET status = 'running', started_at = now() WHERE id = (
				SELECT id FROM render_jobs WHERE status = 'queued' ORDER BY id FOR UPDATE SKIP LOCKED LIMIT 1
			) RETURNING id, production_id)
		UPDATE productions p SET status = 'rendering', updated_at = now() FROM j WHERE p.id = j.production_id
		RETURNING j.id, p.project_dir`).Scan(&jobID, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	output, runErr := runRender(ctx, conn, lock, jobID, name)
	if runErr != nil && ctx.Err() != nil {
		return false, nil // shutdown: the job stays 'running' and the next start requeues it
	}
	if conn.IsClosed() {
		return false, fmt.Errorf("job %d: lost the render lock, the render was stopped", jobID)
	}
	return true, finishRender(conn, jobID, output, runErr)
}

func finishRender(conn *pgx.Conn, jobID int64, output string, runErr error) error {
	jobStatus, prodStatus, msg := "done", "rendered", ""
	if runErr != nil {
		jobStatus, prodStatus, msg = "failed", "failed", runErr.Error()
		log.Printf("render job %d failed", jobID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := conn.Exec(ctx, `WITH j AS (
			UPDATE render_jobs SET status = $2, error = $3, output_path = $4, finished_at = now()
			WHERE id = $1 AND status = 'running' RETURNING production_id)
		UPDATE productions p SET status = $5, output_path = COALESCE(NULLIF($4, ''), p.output_path), updated_at = now()
		FROM j WHERE p.id = j.production_id`, jobID, jobStatus, msg, output, prodStatus)
	return err
}

// tailBuffer keeps the last renderTail bytes of a command's output.
type tailBuffer struct{ b []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > renderTail {
		t.b = t.b[len(t.b)-renderTail:]
	}
	return len(p), nil
}

// renderEnv is all the script sees: no DATABASE_URL, tokens or keys.
func renderEnv() []string {
	path := os.Getenv("PATH")
	if extra := os.Getenv("RENDER_PATH"); extra != "" {
		path = extra + string(os.PathListSeparator) + path
	}
	return []string{"PATH=" + path, "HOME=" + os.Getenv("HOME"), "HF_HUB_OFFLINE=1"}
}

// runRender runs one job and returns the video it produced. conn carries the render lock: if it
// stops answering it is closed and the render killed.
func runRender(ctx context.Context, conn *pgx.Conn, lock *os.File, jobID int64, project string) (string, error) {
	root, dir, err := projectPath(project)
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("render_%d", jobID)
	target := filepath.Join(dir, name+".mp4")
	// a video left by an earlier attempt must not count as this run's result
	if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, renderTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "./full.sh", name)
	cmd.Dir, cmd.Env = dir, renderEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	if lock != nil {
		cmd.ExtraFiles = []*os.File{lock}
	}
	out := &tailBuffer{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start full.sh: %w", err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	tick := time.NewTicker(renderBeat)
	defer tick.Stop()
	for running := true; running; {
		select {
		case err = <-waited:
			running = false
		case <-tick.C:
			if conn.IsClosed() {
				continue
			}
			pctx, stop := context.WithTimeout(context.Background(), renderPingTimeout)
			if conn.Ping(pctx) != nil {
				conn.Close(pctx)
				cancel()
			}
			stop()
		}
	}
	// anything the script left in its process group dies with the job
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState.Success() {
		err = nil
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("timed out after %s", renderTimeout)
		}
		// Postgres text takes neither NUL nor broken UTF-8.
		return "", fmt.Errorf("%w\n%s", err, strings.ToValidUTF8(strings.ReplaceAll(string(out.b), "\x00", ""), ""))
	}
	real, info, err := confined(root, target)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("full.sh exited 0 but did not write %s.mp4 in its folder", name)
	}
	return real, nil
}
