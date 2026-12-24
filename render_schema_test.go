package main

import (
	"context"
	"strconv"
	"testing"
)

// The table definitions a database made before parts rendering has.
var oldSchema = []string{
	"DROP TABLE IF EXISTS render_jobs, production_beats, productions CASCADE",
	`CREATE TABLE productions (
		id BIGSERIAL PRIMARY KEY,
		title TEXT NOT NULL,
		idea TEXT NOT NULL DEFAULT '',
		style_id BIGINT REFERENCES video_styles(id),
		voice_id BIGINT REFERENCES voice_presets(id),
		status TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','review','approved','rendering','rendered','failed')),
		project_dir TEXT NOT NULL DEFAULT '',
		output_path TEXT NOT NULL DEFAULT '',
		notes TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		archived_at TIMESTAMPTZ)`,
	`CREATE TABLE render_jobs (
		id BIGSERIAL PRIMARY KEY,
		production_id BIGINT NOT NULL REFERENCES productions(id),
		status TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','done','failed')),
		error TEXT NOT NULL DEFAULT '',
		output_path TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
		started_at TIMESTAMPTZ,
		finished_at TIMESTAMPTZ)`,
	"CREATE UNIQUE INDEX render_jobs_active ON render_jobs (production_id) WHERE status IN ('queued','running')",
	"INSERT INTO productions (title, status) VALUES ('old', 'approved')",
	"INSERT INTO render_jobs (production_id) VALUES (1)",
}

// Rule 1.
func TestMigratesOldDatabase(t *testing.T) {
	l := testLib(t)
	ctx := context.Background()
	exec := func(sql string) error {
		_, err := l.pool.Exec(ctx, sql)
		return err
	}
	for _, s := range oldSchema {
		if err := exec(s); err != nil {
			t.Fatal(s, err)
		}
	}
	for range 2 {
		if err := initProductions(ctx, l); err != nil {
			t.Fatal(err)
		}
	}
	var partCount, part, priority int
	var kind, status string
	var batch *int64
	var cancel bool
	err := l.pool.QueryRow(ctx, `SELECT p.part_count, j.kind, j.part, j.priority, j.batch_id, j.status, j.cancel_requested
		FROM render_jobs j JOIN productions p ON p.id = j.production_id`).Scan(&partCount, &kind, &part, &priority, &batch, &status, &cancel)
	if err != nil || partCount != 0 || kind != "full" || part != 0 || priority != 0 || batch != nil || status != "queued" || cancel {
		t.Fatal(partCount, kind, part, priority, batch, status, cancel, err)
	}
	if err := exec("UPDATE render_jobs SET status = 'cancelled'"); err != nil {
		t.Fatal("status cancelled refused: ", err)
	}
	for _, s := range []string{"UPDATE render_jobs SET status = 'nope'", "UPDATE render_jobs SET kind = 'nope'", "UPDATE productions SET part_count = 101"} {
		if exec(s) == nil {
			t.Error("accepted: ", s)
		}
	}
	insert := func(kind string, part int) error {
		return exec("INSERT INTO render_jobs (production_id, kind, part) VALUES (1, '" + kind + "', " + strconv.Itoa(part) + ")")
	}
	for _, k := range []struct {
		kind string
		part int
	}{{"part", 1}, {"part", 2}, {"merge", 0}} {
		if err := insert(k.kind, k.part); err != nil {
			t.Fatal(k, err)
		}
	}
	if insert("part", 1) == nil || insert("merge", 0) == nil {
		t.Fatal("two active jobs for one part")
	}
}

// Rule 2.
func TestPartCountIsContent(t *testing.T) {
	l := testLib(t)
	h := testServer(l)
	code, out := call(t, h, "POST", "/productions", `{"title":"a","part_count":3}`)
	if code != 200 || out["part_count"] != 3.0 || out["parts_done"] != 0.0 {
		t.Fatal(code, out)
	}
	for _, body := range []string{`{"part_count":101}`, `{"part_count":-1}`, `{"part_count":"2"}`, `{"part_count":[2]}`, `{"part_count":1e30}`} {
		if code, out := call(t, h, "PATCH", "/productions/1", body); code != 400 {
			t.Error(body, code, out)
		}
	}
	for _, from := range []string{"approved", "rendered", "failed"} {
		setStatus(t, l, 1, from)
		if _, out := call(t, h, "PATCH", "/productions/1", `{"part_count":3}`); out["status"] != from {
			t.Error("same part_count reset approval", out)
		}
		if _, out := call(t, h, "PATCH", "/productions/1", `{"part_count":100}`); out["status"] != "draft" || out["part_count"] != 100.0 {
			t.Error("part_count change from", from, out)
		}
		call(t, h, "PATCH", "/productions/1", `{"part_count":3}`)
	}
}
