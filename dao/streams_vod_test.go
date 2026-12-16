package dao

import (
	"errors"
	"testing"

	"github.com/dgraph-io/ristretto/v2"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/TUM-Dev/gocast/model"
)

// vodStream is the part of model.Stream SetVOD touches, for the reason seriesStream gives.
type vodStream struct {
	gorm.Model
	PlaylistUrl     string
	PlaylistUrlPRES string
	PlaylistUrlCAM  string
	Recording       *bool // nullable, as in the schema
	Private         bool
	LiveNow         bool // written when the stream starts again
}

func (vodStream) TableName() string { return "streams" }

func setupVODTestDB(t *testing.T, s vodStream) {
	t.Helper()
	cache, err := ristretto.NewCache[string, any](&ristretto.Config[string, any]{
		NumCounters: 1e4, MaxCost: 1 << 20, BufferItems: 64,
	})
	if err != nil {
		t.Fatalf("create cache: %v", err)
	}
	Cache = cache
	db, err := gorm.Open(sqlite.Open("file:vod_"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	if err := db.AutoMigrate(&vodStream{}); err != nil {
		t.Fatalf("migrate stream model: %v", err)
	}
	DB = db
	if err := DB.Create(&s).Error; err != nil {
		t.Fatalf("create stream: %v", err)
	}
}

// TestSetVODKeepsTheOtherVersions is stream 81863: the camera's VOD, read before the
// combined one was saved, put the combined version's live URL back.
func TestSetVODKeepsTheOtherVersions(t *testing.T) {
	setupVODTestDB(t, vodStream{
		Model:          gorm.Model{ID: 1},
		PlaylistUrl:    "https://edge/runner/1/COMB/playlist.m3u8",
		PlaylistUrlCAM: "https://edge/runner/1/CAM/playlist.m3u8",
	})
	d := NewStreamsDao()
	if err := d.SetVOD(1, model.COMB, "https://edge/vod/1/COMB/playlist.m3u8", false); err != nil {
		t.Fatal(err)
	}
	if err := d.SetVOD(1, model.CAM, "https://edge/vod/1/CAM/playlist.m3u8", false); err != nil {
		t.Fatal(err)
	}

	var got vodStream
	if err := DB.First(&got, 1).Error; err != nil {
		t.Fatal(err)
	}
	if got.PlaylistUrl != "https://edge/vod/1/COMB/playlist.m3u8" || got.PlaylistUrlCAM != "https://edge/vod/1/CAM/playlist.m3u8" || !*got.Recording {
		t.Errorf("stream = %+v", got)
	}
}

func TestSetVODPrivacy(t *testing.T) {
	for name, c := range map[string]struct {
		stream     vodStream
		vodPrivate bool
		want       bool
	}{
		"first VOD of a private course":    {vodStream{Recording: ptr(false)}, true, true},
		"first VOD of a public course":     {vodStream{Recording: ptr(false)}, false, false},
		"later VOD of a private course":    {vodStream{Recording: ptr(true)}, true, false}, // someone published it since
		"hidden stream of a public course": {vodStream{Recording: ptr(false), Private: true}, false, true},
		"no recording flag yet":            {vodStream{}, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			c.stream.ID = 1
			setupVODTestDB(t, c.stream)
			if err := NewStreamsDao().SetVOD(1, model.PRES, "https://edge/vod/1/PRES/playlist.m3u8", c.vodPrivate); err != nil {
				t.Fatal(err)
			}
			var got vodStream
			if err := DB.First(&got, 1).Error; err != nil {
				t.Fatal(err)
			}
			if got.Private != c.want || !*got.Recording || got.PlaylistUrlPRES == "" {
				t.Errorf("stream = %+v, want private %v", got, c.want)
			}
		})
	}
}

// Starting a stream again clears recording, so the next VOD is its first once more and
// follows the course: given the course's setting, it does not stay public.
func TestSetVODAfterTheStreamStartedAgain(t *testing.T) {
	setupVODTestDB(t, vodStream{Model: gorm.Model{ID: 1}, Recording: ptr(false)})
	d := NewStreamsDao()
	if err := d.SetVOD(1, model.COMB, "https://edge/vod/1/COMB/playlist.m3u8", false); err != nil {
		t.Fatal(err)
	}
	d.SaveCOMBURL(&model.Stream{Model: gorm.Model{ID: 1}}, "https://edge/runner/1/COMB/playlist.m3u8")
	if err := d.SetVOD(1, model.COMB, "https://edge/vod/1/COMB/playlist.m3u8", true); err != nil {
		t.Fatal(err)
	}

	var got vodStream
	if err := DB.First(&got, 1).Error; err != nil {
		t.Fatal(err)
	}
	if !got.Private || !*got.Recording {
		t.Errorf("stream = %+v, want a private recording", got)
	}
}

func TestSetVODRejects(t *testing.T) {
	setupVODTestDB(t, vodStream{Model: gorm.Model{ID: 1}})
	d := NewStreamsDao()
	if err := d.SetVOD(1, "BOGUS", "https://edge/vod/1/x/playlist.m3u8", false); err == nil {
		t.Error("SetVOD of an unknown version = nil, want an error")
	}
	if err := d.SetVOD(2, model.COMB, "https://edge/vod/2/COMB/playlist.m3u8", false); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("SetVOD of a missing stream = %v, want ErrRecordNotFound", err)
	}
	if err := DB.Delete(&vodStream{}, 1).Error; err != nil {
		t.Fatal(err)
	}
	if err := d.SetVOD(1, model.COMB, "https://edge/vod/1/COMB/playlist.m3u8", false); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Errorf("SetVOD of a deleted stream = %v, want ErrRecordNotFound", err)
	}
}

func ptr[T any](v T) *T { return &v }
