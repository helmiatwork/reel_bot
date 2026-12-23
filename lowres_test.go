package main

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestMinSide(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	for _, c := range []struct {
		size string
		want int
	}{{"320x180", 180}, {"1280x720", 720}, {"720x1280", 720}} {
		p := filepath.Join(t.TempDir(), "t.mp4")
		if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size="+c.size+":rate=5:duration=1", "-pix_fmt", "yuv420p", p).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg: %v %s", err, out)
		}
		if got := minSide(p); got != c.want {
			t.Errorf("%s: minSide = %d, want %d", c.size, got, c.want)
		}
		if (minSide(p) < minVideoSide) != (c.want < minVideoSide) {
			t.Errorf("%s: 720p gate disagrees", c.size)
		}
	}
	if minSide("/nonexistent.mp4") != 0 {
		t.Error("unreadable file must give 0 (gate skipped)")
	}
}
