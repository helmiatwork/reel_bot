package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
)

// The render queue: approved productions are built one job at a time. A production with part_count 0 is one
// 'full' job: PRODUCTIONS_DIR/<project_dir>/full.sh <name> writes <name>.mp4 next to itself. Otherwise a
// batch of 'part' jobs (part.sh <name> <number>, kept as parts/NN.mp4) ends in one 'merge' job (render_merge.go).
// Queueing and the HTTP-facing actions are in render_queue.go.
//
// Every transaction that changes jobs locks the production row first, then the jobs.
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

const byUser = "cancelled by user"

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

// projectPath returns the resolved folder of a project after checking it and its script.
func projectPath(name, script string) (root, dir string, err error) {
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
	_, info, err = confined(root, filepath.Join(dir, script))
	if err == nil && (!info.Mode().IsRegular() || info.Mode()&0o111 == 0) {
		err = bad("%s/%s must be an executable file", name, script)
	}
	return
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

// claimed is the job the worker is on.
type claimed struct {
	id, production, batch int64
	kind                  string
	part                  int
	dir                   string // the production's project_dir
	parts                 int    // the production's part_count
}

// renderNext runs the next queued job, if there is one and no earlier script is still alive.
func renderNext(ctx context.Context, conn *pgx.Conn) (bool, error) {
	lock, busy, err := lockRenderFile()
	if err != nil || busy {
		return false, err
	}
	defer lock.Close() // a nil *os.File is fine to close
	j, worked, err := claim(ctx, conn)
	if err != nil || j == nil {
		return worked, err
	}
	output, runErr := runRender(ctx, conn, lock, j)
	if runErr != nil && ctx.Err() != nil {
		return false, nil // shutdown: the job stays 'running' and the next start requeues it
	}
	if conn.IsClosed() {
		return false, fmt.Errorf("job %d: lost the render lock, the render was stopped", j.id)
	}
	return true, finishRender(conn, j, output, runErr)
}

// claim marks the next job running: highest priority, then oldest; a merge only once its batch has
// no part left to run. A job whose production may no longer render is cancelled instead (nil, true).
func claim(ctx context.Context, conn *pgx.Conn) (*claimed, bool, error) {
	j := &claimed{}
	err := conn.QueryRow(ctx, `SELECT id, production_id FROM render_jobs q WHERE status = 'queued' AND (kind <> 'merge' OR NOT EXISTS (
			SELECT 1 FROM render_jobs p WHERE p.batch_id = q.batch_id AND p.kind = 'part' AND p.status IN ('queued','running')))
		ORDER BY cancel_requested DESC, priority DESC, id LIMIT 1`).Scan(&j.id, &j.production)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	run := false
	err = pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(ctx, "SELECT status, project_dir, part_count FROM productions WHERE id = $1 FOR UPDATE",
			j.production).Scan(&status, &j.dir, &j.parts); err != nil {
			return err
		}
		var cancelled bool
		err := tx.QueryRow(ctx, "SELECT COALESCE(batch_id, id), kind, part, cancel_requested FROM render_jobs WHERE id = $1 AND status = 'queued' FOR UPDATE",
			j.id).Scan(&j.batch, &j.kind, &j.part, &cancelled)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // cancelled since it was picked
		}
		if err != nil {
			return err
		}
		if cancelled {
			return endJob(ctx, tx, j, "cancelled", byUser, "")
		}
		switch status {
		case "approved", "rendering", "rendered", "failed":
		default:
			return endJob(ctx, tx, j, "cancelled", "the production is no longer approved (status "+status+")", "")
		}
		run = true
		if _, err := tx.Exec(ctx, "UPDATE render_jobs SET status = 'running', started_at = now() WHERE id = $1", j.id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE productions SET status = 'rendering', updated_at = clock_timestamp() WHERE id = $1", j.production)
		return err
	})
	if err != nil || !run {
		return nil, err == nil, err
	}
	return j, true, nil
}

// finishRender records how a running job ended. A part's video is moved into parts/ here, under the
// production lock, so only a job that ends 'done' replaces the old file.
func finishRender(conn *pgx.Conn, j *claimed, output string, runErr error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT 1 FROM productions WHERE id = $1 FOR UPDATE", j.production); err != nil {
			return err
		}
		var cancelled bool
		err := tx.QueryRow(ctx, "SELECT cancel_requested FROM render_jobs WHERE id = $1 AND status = 'running' FOR UPDATE", j.id).Scan(&cancelled)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if cancelled { // however the program ended
			return endJob(ctx, tx, j, "cancelled", byUser, "")
		}
		if runErr == nil && j.kind == "part" {
			output, runErr = keepPart(j, output)
		}
		if runErr != nil {
			log.Printf("render job %d failed", j.id)
			return endJob(ctx, tx, j, "failed", runErr.Error(), "")
		}
		return endJob(ctx, tx, j, "done", "", output)
	})
}

// endJob writes a job's final state and what follows from it. The caller holds the production lock.
// A part that did not get done cancels its batch's merge; the other parts still run.
func endJob(ctx context.Context, tx pgx.Tx, j *claimed, status, msg, output string) error {
	if _, err := tx.Exec(ctx, "UPDATE render_jobs SET status = $2, error = $3, output_path = $4, finished_at = now() WHERE id = $1",
		j.id, status, msg, output); err != nil {
		return err
	}
	if status != "done" {
		removeOutput(j) // does nothing for a job the worker never claimed (no dir)
		if err := cancelMerge(ctx, tx, j, status); err != nil {
			return err
		}
	}
	if status == "done" && j.kind != "part" {
		if _, err := tx.Exec(ctx, "UPDATE productions SET output_path = $2, updated_at = clock_timestamp() WHERE id = $1", j.production, output); err != nil {
			return err
		}
	}
	return settle(ctx, tx, j.production, j.batch)
}

// removeOutput deletes render_<id>.mp4 of a job that did not end done (the name only, not a link's target).
func removeOutput(j *claimed) {
	root, err := renderRoot()
	if err != nil || !projectDirRe.MatchString(j.dir) {
		return
	}
	if dir, _, err := confined(root, filepath.Join(root, j.dir)); err == nil {
		os.Remove(filepath.Join(dir, fmt.Sprintf("render_%d.mp4", j.id)))
	}
}

// cancelMerge cancels the queued merge of a part's batch, saying which part ended how.
func cancelMerge(ctx context.Context, tx pgx.Tx, j *claimed, how string) error {
	if j.kind != "part" {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE render_jobs SET status = 'cancelled', error = $2, finished_at = now()
		WHERE batch_id = $1 AND kind = 'merge' AND status = 'queued'`, j.batch, fmt.Sprintf("part %d %s", j.part, how))
	return err
}

// settle takes a production out of 'rendering' once it has nothing queued or running: 'rendered' if
// the batch made its final video, else 'failed' if a job of it failed, else back to 'approved'.
func settle(ctx context.Context, tx pgx.Tx, production, batch int64) error {
	_, err := tx.Exec(ctx, `UPDATE productions SET updated_at = clock_timestamp(), status = CASE
			WHEN EXISTS (SELECT 1 FROM render_jobs WHERE production_id = $1 AND COALESCE(batch_id, id) = $2 AND kind <> 'part' AND status = 'done') THEN 'rendered'
			WHEN EXISTS (SELECT 1 FROM render_jobs WHERE production_id = $1 AND COALESCE(batch_id, id) = $2 AND status = 'failed') THEN 'failed'
			ELSE 'approved' END
		WHERE id = $1 AND status = 'rendering'
		AND NOT EXISTS (SELECT 1 FROM render_jobs WHERE production_id = $1 AND status IN ('queued','running'))`, production, batch)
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

// runRender does one job's work and returns the video it produced. A requested cancel kills it.
// conn carries the render lock: if it stops answering it is closed and the render killed.
func runRender(ctx context.Context, conn *pgx.Conn, lock *os.File, j *claimed) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, renderTimeout)
	defer cancel()
	work, err := prepare(ctx, conn, lock, j)
	if err != nil {
		return "", err
	}
	type result struct {
		output string
		err    error
	}
	waited := make(chan result, 1)
	go func() {
		output, err := work(ctx)
		waited <- result{output, err}
	}()
	tick := time.NewTicker(renderBeat)
	defer tick.Stop()
	for {
		select {
		case r := <-waited:
			if r.err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
				r.err = fmt.Errorf("timed out after %s: %w", renderTimeout, r.err)
			}
			return r.output, r.err
		case <-tick.C:
			if conn.IsClosed() {
				continue
			}
			pctx, stop := context.WithTimeout(context.Background(), renderPingTimeout)
			var cancelled bool
			if err := conn.QueryRow(pctx, "SELECT cancel_requested FROM render_jobs WHERE id = $1", j.id).Scan(&cancelled); err != nil {
				conn.Close(pctx)
				cancel()
			} else if cancelled {
				cancel()
			}
			stop()
		}
	}
}

// prepare checks the project again and reads what the job needs from the database; the returned
// function then runs without touching conn.
func prepare(ctx context.Context, conn *pgx.Conn, lock *os.File, j *claimed) (func(context.Context) (string, error), error) {
	script, args := "full.sh", []string{fmt.Sprintf("render_%d", j.id)}
	switch j.kind {
	case "part":
		script, args = "part.sh", append(args, strconv.Itoa(j.part))
	case "merge":
		script = "part.sh"
	}
	root, dir, err := projectPath(j.dir, script)
	if err != nil {
		return nil, err
	}
	name := args[0] + ".mp4"
	target := filepath.Join(dir, name)
	// a video left by an earlier attempt must not count as this run's result
	if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if j.kind == "merge" {
		return prepareMerge(ctx, conn, lock, j, root, dir, target)
	}
	if j.kind == "part" {
		if _, err := partsDir(root, dir); err != nil {
			return nil, err // before the script spends its time
		}
	}
	return func(ctx context.Context) (string, error) {
		if _, err := runCmd(ctx, lock, dir, nil, "./"+script, args...); err != nil {
			return "", err
		}
		real, info, err := confined(root, target)
		if err != nil || !info.Mode().IsRegular() {
			return "", fmt.Errorf("%s exited 0 but did not write %s in its folder", script, name)
		}
		if j.kind == "part" {
			return target, nil // keepPart moves the name, not what a link points to
		}
		return real, nil
	}, nil
}

// runCmd runs one program of a job: its own process group, the scrubbed env and the render flock.
// The group dies with ctx and when the program ends. Without stdout, output goes into the error's tail.
func runCmd(ctx context.Context, lock *os.File, dir string, stdout io.Writer, path string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir, cmd.Env = dir, renderEnv()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	if lock != nil {
		cmd.ExtraFiles = []*os.File{lock}
	}
	out := &tailBuffer{}
	cmd.Stdout, cmd.Stderr = out, out
	if stdout != nil {
		cmd.Stdout = stdout
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start %s: %w", filepath.Base(path), err)
	}
	err := cmd.Wait()
	// anything left in the process group dies with the job
	syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState.Success() {
		err = nil
	}
	// Postgres text takes neither NUL nor broken UTF-8.
	tail := strings.ToValidUTF8(strings.ReplaceAll(string(out.b), "\x00", ""), "")
	if err != nil {
		err = fmt.Errorf("%w\n%s", err, tail)
	}
	return tail, err
}
