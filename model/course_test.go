package model

import (
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"gorm.io/gorm"
)

func TestShouldGenerateSubtitles(t *testing.T) {
	// Test case 1: No language set
	t.Run("NoLanguageSet", func(t *testing.T) {
		course := Course{
			Language: sql.NullString{Valid: false},
		}
		assert.False(t, course.ShouldGenerateSubtitles(COMB, 0))
		assert.False(t, course.ShouldGenerateSubtitles(PRES, 1))
		assert.False(t, course.ShouldGenerateSubtitles(CAM, 1))
	})

	// Test case 2: Self-stream (lectureHallID == 0)
	t.Run("SelfStream", func(t *testing.T) {
		course := Course{
			Language: sql.NullString{String: "en", Valid: true},
		}
		assert.True(t, course.ShouldGenerateSubtitles(COMB, 0))
		assert.False(t, course.ShouldGenerateSubtitles(PRES, 0))
		assert.False(t, course.ShouldGenerateSubtitles(CAM, 0))
	})

	// Test case 3: Lecture hall stream - SourceModeCAMOnly
	t.Run("LectureHall_CAMOnly", func(t *testing.T) {
		pref := []SourcePreference{{LectureHallID: 1, SourceMode: SourceModeCAMOnly}}
		prefBytes, _ := json.Marshal(pref)
		course := Course{
			Language:          sql.NullString{String: "en", Valid: true},
			SourcePreferences: string(prefBytes),
		}
		assert.False(t, course.ShouldGenerateSubtitles(COMB, 1))
		assert.False(t, course.ShouldGenerateSubtitles(PRES, 1))
		assert.True(t, course.ShouldGenerateSubtitles(CAM, 1))
	})

	// Test case 4: Lecture hall stream - SourceModePRESOnly
	t.Run("LectureHall_PRESOnly", func(t *testing.T) {
		pref := []SourcePreference{{LectureHallID: 1, SourceMode: SourceModePRESOnly}}
		prefBytes, _ := json.Marshal(pref)
		course := Course{
			Language:          sql.NullString{String: "en", Valid: true},
			SourcePreferences: string(prefBytes),
		}
		assert.False(t, course.ShouldGenerateSubtitles(COMB, 1))
		assert.True(t, course.ShouldGenerateSubtitles(PRES, 1))
		assert.False(t, course.ShouldGenerateSubtitles(CAM, 1))
	})

	// Test case 5: Lecture hall stream - SourceModeCOMB (default behavior if preference exists but not CAM/PRES only)
	t.Run("LectureHall_COMB", func(t *testing.T) {
		pref := []SourcePreference{{LectureHallID: 1, SourceMode: SourceModeCOMB}}
		prefBytes, _ := json.Marshal(pref)
		course := Course{
			Language:          sql.NullString{String: "en", Valid: true},
			SourcePreferences: string(prefBytes),
		}
		assert.False(t, course.ShouldGenerateSubtitles(COMB, 1))
		assert.True(t, course.ShouldGenerateSubtitles(PRES, 1)) // Default to PRES if COMB is preferred
		assert.False(t, course.ShouldGenerateSubtitles(CAM, 1))
	})

	// Test case 6: Lecture hall stream - No specific source preference for the given lecture hall
	t.Run("LectureHall_NoSpecificPreference", func(t *testing.T) {
		pref := []SourcePreference{{LectureHallID: 99, SourceMode: SourceModeCAMOnly}} // Preference for another LH
		prefBytes, _ := json.Marshal(pref)
		course := Course{
			Language:          sql.NullString{String: "en", Valid: true},
			SourcePreferences: string(prefBytes),
		}
		assert.False(t, course.ShouldGenerateSubtitles(COMB, 1))
		assert.True(t, course.ShouldGenerateSubtitles(PRES, 1)) // Default to PRES
		assert.False(t, course.ShouldGenerateSubtitles(CAM, 1))
	})

	// Test case 7: Lecture hall stream - Empty SourcePreferences string
	t.Run("LectureHall_EmptySourcePreferences", func(t *testing.T) {
		course := Course{
			Language:          sql.NullString{String: "en", Valid: true},
			SourcePreferences: "", // Empty string, GetSourcePreference will return empty slice
		}
		assert.False(t, course.ShouldGenerateSubtitles(COMB, 1))
		assert.True(t, course.ShouldGenerateSubtitles(PRES, 1)) // Default to PRES
		assert.False(t, course.ShouldGenerateSubtitles(CAM, 1))
	})

	// Test case 8: Lecture hall stream - Invalid SourcePreferences string
	t.Run("LectureHall_InvalidSourcePreferences", func(t *testing.T) {
		course := Course{
			Language:          sql.NullString{String: "en", Valid: true},
			SourcePreferences: "invalid json", // Invalid JSON, GetSourcePreference will return empty slice
		}
		assert.False(t, course.ShouldGenerateSubtitles(COMB, 1))
		assert.True(t, course.ShouldGenerateSubtitles(PRES, 1)) // Default to PRES
		assert.False(t, course.ShouldGenerateSubtitles(CAM, 1))
	})
}

func TestValidateCourseName(t *testing.T) {
	valid := []string{
		"Funktionale Programmierung und Verifikation (IN0003)",
		"Analysis I/II",
		"Einführung in die Informatik",
		"../../escaped", // path-like, but harmless once sanitized for filesystem use
	}
	for _, name := range valid {
		if err := validateCourseName(name); err != nil {
			t.Errorf("validateCourseName(%q) = %v, want nil", name, err)
		}
	}

	invalid := map[string]string{
		"empty":      "",
		"whitespace": "   ",
		"dot":        ".",
		"dotdot":     "..",
		"nul byte":   "course\x00name",
		"newline":    "course\nname",
		"too long":   strings.Repeat("a", 256),
	}
	for label, name := range invalid {
		if err := validateCourseName(name); err == nil {
			t.Errorf("validateCourseName(%s) = nil, want error", label)
		}
	}
}

func TestUniqueCourses(t *testing.T) {
	a, b, c := Course{Model: gorm.Model{ID: 1}, Name: "first"}, Course{Model: gorm.Model{ID: 2}}, Course{Model: gorm.Model{ID: 1}, Name: "dup"}
	got := UniqueCourses([]Course{a, b, c})
	if len(got) != 2 || got[0].Name != "first" || got[1].ID != 2 {
		t.Errorf("UniqueCourses kept %+v, want the first course 1 then course 2", got)
	}
	if got := UniqueCourses(nil); got == nil || len(got) != 0 {
		t.Errorf("UniqueCourses(nil) = %#v, want an empty non-nil slice", got)
	}
}

func TestGetNextLecture(t *testing.T) {
	now := time.Now()
	earliest := Stream{Model: gorm.Model{ID: 1}, Start: now.Add(2 * time.Hour), End: now.Add(3 * time.Hour)}
	later := Stream{Model: gorm.Model{ID: 2}, Start: now.Add(4 * time.Hour), End: now.Add(5 * time.Hour)}
	live := Stream{Model: gorm.Model{ID: 3}, Start: now.Add(time.Hour), End: now.Add(2 * time.Hour), LiveNow: true}
	expired := Stream{Model: gorm.Model{ID: 4}, Start: now.Add(-2 * time.Hour), End: now.Add(-time.Hour)}
	endedEarly := Stream{Model: gorm.Model{ID: 5}, Start: now.Add(-time.Hour), End: now.Add(time.Hour), Ended: true}
	private := Stream{Model: gorm.Model{ID: 6}, Start: now.Add(time.Hour), End: now.Add(2 * time.Hour), Private: true}

	tests := []struct {
		name    string
		streams []Stream
		want    uint
	}{
		{"earliest upcoming", []Stream{later, earliest}, earliest.ID},
		{"skips live", []Stream{later, live}, later.ID},
		{"skips expired", []Stream{later, expired}, later.ID},
		{"skips ended before its scheduled end", []Stream{later, endedEarly}, later.ID},
		{"skips private for anonymous users", []Stream{later, private}, later.ID},
		{"none left", []Stream{live, expired, endedEarly}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			course := Course{Streams: tt.streams}
			if got := course.GetNextLecture(nil).ID; got != tt.want {
				t.Errorf("GetNextLecture(nil).ID = %d, want %d", got, tt.want)
			}
		})
	}
}
