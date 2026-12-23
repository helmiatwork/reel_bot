package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The server's own side of rendering in parts: keeping each part's video and joining them.

func partFile(part int) string { return fmt.Sprintf("%02d.mp4", part) }

// partsDir makes dir/parts and returns it resolved, refusing one that leads out of PRODUCTIONS_DIR.
func partsDir(root, dir string) (string, error) {
	path := filepath.Join(dir, "parts")
	if err := os.Mkdir(path, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	real, info, err := confined(root, path)
	if err == nil && !info.IsDir() {
		err = bad("%s is not a folder", path)
	}
	return real, err
}

// keepPart moves a part's finished video to parts/NN.mp4, replacing an older one.
func keepPart(j *claimed, output string) (string, error) {
	// a link would move as a link, pointing at whatever the script chose
	if info, err := os.Lstat(output); err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("part.sh did not write %s as a regular file", filepath.Base(output))
	}
	root, err := renderRoot()
	if err != nil {
		return "", err
	}
	parts, err := partsDir(root, filepath.Dir(output))
	if err != nil {
		return "", err
	}
	kept := filepath.Join(parts, partFile(j.part))
	return kept, os.Rename(output, kept)
}

// prepareMerge checks that every part's latest job is done and its file is there, and returns the work
// that joins them into target.
func prepareMerge(ctx context.Context, conn *pgx.Conn, lock *os.File, j *claimed, root, dir, target string) (func(context.Context) (string, error), error) {
	rows, err := conn.Query(ctx, `SELECT DISTINCT ON (part) part, status FROM render_jobs
		WHERE production_id = $1 AND kind = 'part' ORDER BY part, id DESC`, j.production)
	if err != nil {
		return nil, err
	}
	latest := map[int]string{}
	var part int
	var status string
	if _, err := pgx.ForEachRow(rows, []any{&part, &status}, func() error { latest[part] = status; return nil }); err != nil {
		return nil, err
	}
	folder, err := partsDir(root, dir)
	if err != nil {
		return nil, err
	}
	files := make([]string, j.parts)
	for i := range files {
		n := i + 1
		if latest[n] != "done" {
			return nil, fmt.Errorf("cannot merge: the latest render of part %d is not done (%s)", n, orNone(latest[n]))
		}
		real, info, err := confined(root, filepath.Join(folder, partFile(n)))
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("cannot merge: the video of part %d is missing from parts/", n)
		}
		files[i] = real
	}
	return func(ctx context.Context) (string, error) { return merge(ctx, lock, root, dir, files, target) }, nil
}

func orNone(status string) string {
	if status == "" {
		return "never rendered"
	}
	return status
}

// merge joins files without re-encoding, which is only right when their streams match.
func merge(ctx context.Context, lock *os.File, root, dir string, files []string, target string) (string, error) {
	var first []string
	var list strings.Builder
	for i, f := range files {
		got, err := probe(ctx, lock, dir, f)
		if err != nil {
			return "", fmt.Errorf("cannot read part %d: %w", i+1, err)
		}
		if i == 0 {
			first = got
		}
		for n, v := range got {
			if v != first[n] {
				return "", fmt.Errorf("cannot merge: part %d does not match part 1: %s is %q, part 1 has %q", i+1, streamFields[n], v, first[n])
			}
		}
		fmt.Fprintf(&list, "file '%s'\n", strings.ReplaceAll(f, "'", `'\''`))
	}
	tmp, err := os.CreateTemp("", "reelbot-concat-*.txt")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(list.String())
	if err := errors.Join(err, tmp.Close()); err != nil {
		return "", err
	}
	if _, err := runCmd(ctx, lock, dir, nil, lookTool("ffmpeg"), "-nostdin", "-v", "error", "-protocol_whitelist", "file",
		"-f", "concat", "-safe", "0", "-i", tmp.Name(), "-map", "0:v:0", "-map", "0:a:0?", "-c", "copy", target); err != nil {
		return "", fmt.Errorf("ffmpeg concat: %w", err)
	}
	real, info, err := confined(root, target)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("ffmpeg did not write %s", filepath.Base(target))
	}
	return real, nil
}

var streamFields = [...]string{"video codec", "width", "height", "frame rate", "audio (present or absent)",
	"audio codec", "sample rate", "channels", "stream layout"}

// probe returns what must be equal between parts, in the order of streamFields.
func probe(ctx context.Context, lock *os.File, dir, file string) ([]string, error) {
	var out bytes.Buffer
	// -f mov: a part is an mp4, never a playlist that would make ffmpeg read other files
	if _, err := runCmd(ctx, lock, dir, &out, lookTool("ffprobe"), "-v", "error", "-f", "mov", "-show_entries",
		"stream=codec_type,codec_name,width,height,r_frame_rate,sample_rate,channels", "-of", "json", file); err != nil {
		return nil, err
	}
	var parsed struct {
		Streams []struct {
			Type       string `json:"codec_type"`
			Codec      string `json:"codec_name"`
			Width      int    `json:"width"`
			Height     int    `json:"height"`
			Rate       string `json:"r_frame_rate"`
			SampleRate string `json:"sample_rate"`
			Channels   int    `json:"channels"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		return nil, err
	}
	f := make([]string, len(streamFields))
	f[4] = "absent"
	var layout []string
	video := false
	for _, s := range parsed.Streams {
		layout = append(layout, s.Type)
		switch {
		case s.Type == "video" && !video:
			video = true
			f[0], f[1], f[2], f[3] = s.Codec, strconv.Itoa(s.Width), strconv.Itoa(s.Height), s.Rate
		case s.Type == "audio" && f[4] == "absent":
			f[4], f[5], f[6], f[7] = "present", s.Codec, s.SampleRate, strconv.Itoa(s.Channels)
		}
	}
	if !video {
		return nil, errors.New("it has no video stream")
	}
	f[8] = strings.Join(layout, ",")
	return f, nil
}

// lookTool finds a program on the PATH renders get (RENDER_PATH first): launchd's own PATH is short.
func lookTool(name string) string {
	for _, kv := range renderEnv() {
		if path, ok := strings.CutPrefix(kv, "PATH="); ok {
			for _, dir := range filepath.SplitList(path) {
				if p, err := exec.LookPath(filepath.Join(dir, name)); err == nil && filepath.IsAbs(p) {
					return p
				}
			}
		}
	}
	return name
}
