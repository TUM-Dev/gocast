package actions

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tum-dev/gocast/runner/config"
	"github.com/tum-dev/gocast/runner/protobuf"
)

// fakeFFmpeg puts an ffmpeg on PATH that records its arguments and exits with the given code.
func fakeFFmpeg(t *testing.T, exit string, writeSegment ...bool) (argsFile string) {
	t.Helper()
	body := ""
	if len(writeSegment) > 0 && writeSegment[0] {
		// like a real ffmpeg that received data
		body += "touch \"$rec/00000.ts\"\n"
	}
	return fakeFFmpegScript(t, body+"exit "+exit+"\n")
}

// fakeFFmpegScript puts an ffmpeg on PATH that records its arguments and runs body, with
// $rec set to the recording directory.
func fakeFFmpegScript(t *testing.T, body string) (argsFile string) {
	t.Helper()
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	// the last argument is the playlist path
	script := "#!/bin/sh\necho \"$@\" > " + argsFile + "\nfor a; do last=$a; done\nrec=$(dirname \"$last\")\n" + body
	if err := os.WriteFile(filepath.Join(dir, "ffmpeg"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return argsFile
}

func shortStallTimeout(t *testing.T) {
	t.Helper()
	prev := streamStallTimeout
	// well above how long the fake takes to start, especially under -race
	streamStallTimeout = 500 * time.Millisecond
	t.Cleanup(func() { streamStallTimeout = prev })
}

func TestStreamRetriesSourceThatDeliversNothing(t *testing.T) {
	shortStallTimeout(t)
	// connected, but blocked on a source that sends no media
	fakeFFmpegScript(t, "exec sleep 30\n")
	start := time.Now()
	err := runStream(t, map[string]any{"streamEnd": time.Now().Add(time.Hour)})
	if !errors.Is(err, errStreamStalled) || IsAbortingError(err) {
		t.Fatalf("want a retryable stall error, got %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("stall took %s to detect", took)
	}
}

func TestStreamDoesNotStallWhileWriting(t *testing.T) {
	shortStallTimeout(t)
	// runs for three times the stall timeout, writing all along
	fakeFFmpegScript(t, "for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do touch \"$rec/00000.ts\"; sleep 0.1; done\nexit 0\n")
	err := runStream(t, map[string]any{"streamEnd": time.Now().Add(time.Hour)})
	if errors.Is(err, errStreamStalled) {
		t.Fatalf("a stream that keeps writing was cut off: %v", err)
	}
}

func TestSelfStreamWaitingForPublisherIsNotStalled(t *testing.T) {
	shortStallTimeout(t)
	fakeFFmpegScript(t, "sleep 1.5\nexit 0\n")
	err := runStream(t, map[string]any{"streamEnd": time.Now().Add(time.Hour), "selfStream": true})
	if errors.Is(err, errStreamStalled) {
		t.Fatalf("a self-stream waiting for its publisher was cut off: %v", err)
	}
}

func runStream(t *testing.T, d map[string]any) error {
	t.Helper()
	config.Config.SegmentPath = t.TempDir()
	d["streamID"] = uint64(1)
	d["streamVersion"] = "STREAM_VERSION_COMBINED"
	d["input"] = "rtmp://ingest/slug-1"
	notify := make(chan *protobuf.Notification, 8)
	return Stream(t.Context(), slog.New(slog.NewTextHandler(io.Discard, nil)), notify, d, testBroker())
}

func TestStreamDurationOnlyForScheduledSources(t *testing.T) {
	for _, self := range []bool{false, true} {
		args := fakeFFmpeg(t, "0")
		_ = runStream(t, map[string]any{"streamEnd": time.Now().Add(time.Hour), "selfStream": self})
		got, err := os.ReadFile(args)
		if err != nil {
			t.Fatal(err)
		}
		if has := strings.Contains(string(got), "-t "); has == self {
			t.Errorf("selfStream=%v: has -t = %v, args: %s", self, has, got)
		}
	}
}

func TestSelfStreamRetriesAfterScheduledEndWithinGrace(t *testing.T) {
	fakeFFmpeg(t, "1")
	err := runStream(t, map[string]any{
		"streamEnd":        time.Now().Add(-time.Minute),
		"selfStream":       true,
		selfStreamLastLive: time.Now().Add(-5 * time.Minute),
	})
	if err == nil || IsAbortingError(err) {
		t.Fatalf("want a retryable error while the publisher may come back, got %v", err)
	}
}

func TestSelfStreamEndsAfterScheduledEndOnceGraceIsOver(t *testing.T) {
	args := fakeFFmpeg(t, "1")
	err := runStream(t, map[string]any{
		"streamEnd":        time.Now().Add(-time.Hour),
		"selfStream":       true,
		selfStreamLastLive: time.Now().Add(-selfStreamGrace - time.Minute),
	})
	if err != nil {
		t.Fatalf("want nil, got %v", err)
	}
	if _, statErr := os.Stat(args); statErr == nil {
		t.Error("ffmpeg ran although the grace was over")
	}
}

func TestSelfStreamRetriesWhenPublisherDisconnectsBeforeEnd(t *testing.T) {
	fakeFFmpeg(t, "0")
	err := runStream(t, map[string]any{"streamEnd": time.Now().Add(time.Hour), "selfStream": true})
	if err == nil {
		t.Fatal("a clean ffmpeg exit before the end must be retried")
	}
}

func TestSelfStreamShortConnectionRefreshesGrace(t *testing.T) {
	fakeFFmpeg(t, "1", true)
	d := map[string]any{
		"streamEnd":        time.Now().Add(-time.Hour),
		"selfStream":       true,
		selfStreamLastLive: time.Now().Add(-selfStreamGrace + time.Minute),
	}
	if err := runStream(t, d); err == nil {
		t.Fatal("want a retryable error")
	}
	if got := d[selfStreamLastLive].(time.Time); time.Since(got) > time.Minute {
		t.Errorf("a connection that delivered segments did not refresh lastLive: %v ago", time.Since(got))
	}
}

func TestSelfStreamFailedConnectionKeepsLastLive(t *testing.T) {
	fakeFFmpeg(t, "1")
	last := time.Now().Add(-5 * time.Minute)
	d := map[string]any{"streamEnd": time.Now().Add(-time.Hour), "selfStream": true, selfStreamLastLive: last}
	_ = runStream(t, d)
	if got := d[selfStreamLastLive].(time.Time); !got.Equal(last) {
		t.Errorf("lastLive moved to %v without any data", got)
	}
}
