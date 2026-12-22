package actions

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tum-dev/gocast/runner/config"
)

// fakeFFprobe puts an ffprobe on PATH that reports every file as five seconds long.
func fakeFFprobe(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\necho '{\"format\":{\"duration\":\"5\"}}'\n"
	if err := os.WriteFile(filepath.Join(dir, "ffprobe"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// The grace is time for a person to notice a mistake. A five second recording gets as much
// of it as a lecture.
func TestCheckVoDGraceIgnoresVideoLength(t *testing.T) {
	fakeFFprobe(t)
	cases := map[string]struct{ setting, want time.Duration }{
		"configured":            {setting: 30 * time.Minute, want: 30 * time.Minute},
		"setting did not parse": {setting: 0, want: 2 * time.Hour},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			prev := config.Config.RecordingGrace
			config.Config.RecordingGrace = tc.setting
			t.Cleanup(func() { config.Config.RecordingGrace = prev })

			dir := t.TempDir()
			d := map[string]any{"streamID": uint64(7), "streamVersion": "STREAM_VERSION_CAMERA", "recordingDir": dir, "vodPath": "vod.mp4"}
			earliest := time.Now().Add(tc.want).Unix()
			if err := CheckVoD(context.Background(), testLogger(), nil, d, nil); err != nil {
				t.Fatal(err)
			}
			latest := time.Now().Add(tc.want).Unix()

			markers, err := filepath.Glob(filepath.Join(dir, ".del-*"))
			if err != nil || len(markers) != 1 {
				t.Fatalf("want one deletion marker, got %v (%v)", markers, err)
			}
			due, err := strconv.ParseInt(strings.TrimPrefix(filepath.Base(markers[0]), ".del-"), 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			if due < earliest || due > latest {
				t.Errorf("deletion is due in %s, want %s", time.Until(time.Unix(due, 0)).Round(time.Second), tc.want)
			}
		})
	}
}
