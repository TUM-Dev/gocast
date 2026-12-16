package ffmpeg

import (
	"context"
	"fmt"
	"math"
	"os/exec"

	"github.com/tidwall/gjson"
)

// Duration returns the duration of the first stream in an FFProbeResult or 0
func (r *FFProbeResult) Duration() float64 {
	return gjson.Get(r.raw, "format.duration").Float()
}

// Codec returns the codec (e.g. h264) of an audio or video stream in an FFProbeResult or ""
func (r *FFProbeResult) Codec(codecType string) string {
	nStreams := gjson.Get(r.raw, "streams.#").Int()
	for i := 0; i < int(nStreams); i++ {
		if gjson.Get(r.raw, fmt.Sprintf("streams.%d.codec_type", i)).String() == codecType {
			return gjson.Get(r.raw, fmt.Sprintf("streams.%d.codec_name", i)).String()
		}
	}
	return ""
}

// PixelFormat returns the pixel format (e.g. yuv420p) of the first video stream in an
// FFProbeResult or ""
func (r *FFProbeResult) PixelFormat() string {
	nStreams := gjson.Get(r.raw, "streams.#").Int()
	for i := 0; i < int(nStreams); i++ {
		if gjson.Get(r.raw, fmt.Sprintf("streams.%d.codec_type", i)).String() == "video" {
			return gjson.Get(r.raw, fmt.Sprintf("streams.%d.pix_fmt", i)).String()
		}
	}
	return ""
}

// Level returns the level of a FFProbeResult if in h264 or ""
func (r *FFProbeResult) Level() string {
	return gjson.Get(r.raw, "streams.0.level").String()
}

// Container returns the container(e.g. mp4, mkv, ...) of a FFProbeResult or ""
func (r *FFProbeResult) Container() string {
	return gjson.Get(r.raw, "format.format_name").String()
}

// FFProbeResult holds the results of a ffprobe execution
type FFProbeResult struct {
	raw string
}

// Probe ffprobes the given file
func Probe(ctx context.Context, file string) (*FFProbeResult, error) {
	out, err := exec.CommandContext(ctx, "ffprobe",
		"-v", "quiet",
		"-print_format", "json",
		"-show_format", "-show_streams", file).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("execute ffprobe: %w", err)
	}
	return &FFProbeResult{raw: string(out)}, err
}

// ProbeAudioStart reports the first audio track's codec and whether it starts
// within one audio packet of the recording's start. HLS can report the same
// start_time for every track even when the first audio packet arrives later.
func ProbeAudioStart(ctx context.Context, file string) (codec string, aligned bool, err error) {
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "quiet", "-of", "json",
		"-select_streams", "a:0", "-read_intervals", "%+#1",
		"-show_entries", "stream=codec_name:format=start_time:packet=pts_time,duration_time", file).Output()
	if err != nil {
		return "", false, fmt.Errorf("execute ffprobe: %w", err)
	}
	info := gjson.ParseBytes(out)
	start := info.Get("format.start_time")
	first := info.Get("packets.0.pts_time")
	// Re-encoding can itself add one frame of encoder delay.
	aligned = start.Exists() && first.Exists() &&
		math.Abs(first.Float()-start.Float()) <= info.Get("packets.0.duration_time").Float()
	return info.Get("streams.0.codec_name").String(), aligned, nil
}
