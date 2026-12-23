package main

import "testing"

func TestRelPathPerKind(t *testing.T) {
	for kind, want := range map[string]string{"video": "video/", "audio": "audio/", "image": "image/"} {
		got := relPath(kind, "0123456789abcdef", "/x/clip one.mp4")
		if len(got) < len(want) || got[:len(want)] != want {
			t.Errorf("%s: got %q, want prefix %q", kind, got, want)
		}
	}
}
