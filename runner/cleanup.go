package runner

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tum-dev/gocast/runner/config"

	cp "github.com/otiai10/copy"
)

// livestreamCleanup runs every minute and checks for files
//   - prefixed .del- in config.Config.SegmentPath and deletes their directories
//     if they are older than config.Config.RecordingGrace and nothing was recorded since
//   - prefixed .keep- in config.Config.SegmentPath and moves them to config.Config.ErrorPath
//     if they are older than two hours
//   - empty directories in config.Config.SegmentPath and deletes them once they have been
//     empty for emptyDirGrace
func (r *Runner) livestreamCleanup(ctx context.Context, log *slog.Logger) {
	log.Info("Starting livestream cleanup")
	for {
		remove, backup, err := determineCleanableDirectories(config.Config.SegmentPath)
		if err != nil {
			log.Error("Couldn't determine all directories to clean up", "err", err)
		}
		log.Debug("determined directories for removal/backup", "remove", remove, "backup", backup)
		// continue anyway, there might be actionable items

		for d, t := range remove {
			log.Debug("checking directory marked for deletion", "dir", d, "time", t)
			if !t.Before(time.Now()) {
				continue
			}
			log.Debug("attempting deletion", "dir", d)
			if err := os.RemoveAll(d); err != nil {
				log.Error("Couldn't remove directory", "dir", d, "err", err)
			}
		}

		for d, t := range backup {
			log.Debug("checking directory marked for backup", "dir", d, "time", t)
			if !t.Before(time.Now()) {
				continue
			}
			dstDir := filepath.Join(config.Config.ErrorPath, strings.TrimPrefix(d, config.Config.SegmentPath))
			log.Debug("attempting backup", "src", d, "dst", dstDir)
			if err := cp.Copy(d, dstDir); err != nil {
				log.Error("Couldn't backup directory", "dir", d, "err", err)
				continue
			}
			log.Debug("deleting backed-up directory", "dir", d)
			if err := os.RemoveAll(d); err != nil {
				log.Error("Couldn't remove directory", "dir", d, "err", err)
			}
		}

		select {
		case <-ctx.Done():
			log.Debug("Context done, stopping livestream cleanup")
			return
		case <-time.After(time.Minute):
		}
	}
}

// uploadMaxAge is how long an uploaded file may stay in config.Config.UploadPath. The
// import deletes it itself, so what is left was orphaned by a crash or a restart.
const uploadMaxAge = 24 * time.Hour

// uploadCleanup removes files in config.Config.UploadPath that are older than uploadMaxAge.
func (r *Runner) uploadCleanup(ctx context.Context, log *slog.Logger) {
	for {
		entries, err := os.ReadDir(config.Config.UploadPath)
		if err != nil && !os.IsNotExist(err) {
			log.Error("Couldn't read upload directory", "err", err)
		}
		for _, e := range entries {
			info, err := e.Info()
			if err != nil || e.IsDir() || time.Since(info.ModTime()) < uploadMaxAge {
				continue
			}
			f := filepath.Join(config.Config.UploadPath, e.Name())
			log.Debug("removing stale upload", "file", f)
			if err := os.Remove(f); err != nil {
				log.Error("Couldn't remove stale upload", "file", f, "err", err)
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

// emptyDirGrace is how long an empty directory is left alone. A stream's directory is
// created empty and stays so until ffmpeg has connected and written the first segment,
// which takes seconds. Removing it then fails the stream, and a runner that just started
// gets its first jobs right as this cleanup runs. A stream whose source stays unreachable
// for longer loses the directory, but every retry of the action creates it again.
const emptyDirGrace = 10 * time.Minute

func determineCleanableDirectories(path string) (remove map[string]time.Time, backup map[string]time.Time, err error) {
	remove = make(map[string]time.Time)
	backup = make(map[string]time.Time)
	err = filepath.WalkDir(path, func(path string, d fs.DirEntry, err error) error {
		if d == nil {
			return nil
		}
		//nolint:all
		if strings.HasPrefix(d.Name(), ".del-") {
			t, err := parseUnix(d.Name()[5:])
			if err != nil {
				return err
			}
			if recordedAfter(path) {
				return nil
			}
			remove[filepath.Dir(path)] = t
		} else if strings.HasPrefix(d.Name(), ".keep-") {
			t, err := parseUnix(d.Name()[6:])
			if err != nil {
				return err
			}
			backup[filepath.Dir(path)] = t
		} else if d.IsDir() && path != config.Config.SegmentPath {
			// find empty directories
			dir, err := os.ReadDir(path)
			if err != nil {
				return err
			}
			if len(dir) == 0 {
				info, err := d.Info()
				if err != nil {
					return err
				}
				remove[path] = info.ModTime().Add(emptyDirGrace)
			}
		}
		return nil
	})
	return remove, backup, err
}

// recordedAfter reports whether the recording next to marker was written to after it. A
// self-stream that was ended by hand and is published again records into the same directory.
// The marker MUST NOT delete that part, whose own VoD check writes a new one.
func recordedAfter(marker string) bool {
	m, err := os.Stat(marker)
	if err != nil {
		return true // nothing to act on, the next pass looks again
	}
	p, err := os.Stat(filepath.Join(filepath.Dir(marker), "playlist.m3u8"))
	return err == nil && p.ModTime().After(m.ModTime())
}

func parseUnix(t string) (time.Time, error) {
	unixSec, err := strconv.ParseInt(t, 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse time %q :%w", t, err)
	}
	return time.Unix(unixSec, 0), nil
}
