package actions

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tum-dev/gocast/runner/pkg/ffmpeg"
)

// convertAudioVOD replaces audioDir in full. If the source has no audio, the
// previous rendition stays on disk and the caller must invalidate its reference.
func convertAudioVOD(ctx context.Context, inputPlaylist, audioDir string) (bool, error) {
	audioDir = filepath.Clean(audioDir)
	codec, aligned, err := ffmpeg.ProbeAudioStart(ctx, inputPlaylist)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		return false, fmt.Errorf("probe audio source: %w", err)
	}
	if codec == "" {
		return false, nil
	}

	if err := os.MkdirAll(filepath.Dir(audioDir), os.ModePerm); err != nil {
		return false, fmt.Errorf("create audio parent directory: %w", err)
	}
	// Write to a temporary directory first, then replace audioDir so a potential shorter
	// replacement recording leaves no segments from the previous one.
	workDir, err := os.MkdirTemp(filepath.Dir(audioDir), ".audio-")
	if err != nil {
		return false, fmt.Errorf("create audio work directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(workDir) }()

	args := []string{"-nostdin", "-y", "-v", "warning", "-xerror", "-abort_on", "empty_output", "-i", inputPlaylist, "-map", "0:a:0", "-vn"}
	if codec == "aac" && aligned {
		args = append(args, "-c:a", "copy")
	} else {
		// An audio-only player starts at the first sample. Pad a late track with
		// silence so switching modes keeps the same position in the lecture.
		args = append(args, "-af", "aresample=async=1:first_pts=0", "-c:a", "aac", "-b:a", "128k")
	}
	args = append(args,
		"-f", "hls", "-hls_time", "20", "-hls_playlist_type", "vod",
		"-hls_segment_filename", filepath.Join(workDir, "%05d.ts"),
		filepath.Join(workDir, "playlist.m3u8"),
	)
	command := exec.CommandContext(ctx, "ffmpeg", args...)
	command.WaitDelay = 10 * time.Second
	var stderr audioVODLog
	command.Stderr = &stderr
	err = command.Run()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		return false, fmt.Errorf("convert audio VOD: %w: %s", err, stderr.String())
	}
	if stderr.skippedSegment {
		return false, fmt.Errorf("audio source has unreadable segments: %s", stderr.String())
	}
	if err := replaceVOD(workDir, audioDir); err != nil {
		return false, fmt.Errorf("publish audio VOD: %w", err)
	}
	return true, nil
}

// The HLS demuxer skips unreadable segments with a warning even with -xerror.
// Later diagnostics can push that warning out of the log tail.
type audioVODLog struct {
	tailBuffer
	skippedSegment bool
	overlap        string
}

func (l *audioVODLog) Write(p []byte) (int, error) {
	const skipped = "failed too many times, skipping"
	text := l.overlap + string(p)
	l.skippedSegment = l.skippedSegment || strings.Contains(text, skipped)
	// A pipe write can split the warning anywhere, so keep enough for the next one.
	l.overlap = text[max(0, len(text)-len(skipped)+1):]
	return l.tailBuffer.Write(p)
}
