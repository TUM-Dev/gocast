package dao

import (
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
	Recording       bool
	Private         bool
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
	if got.PlaylistUrl != "https://edge/vod/1/COMB/playlist.m3u8" || got.PlaylistUrlCAM != "https://edge/vod/1/CAM/playlist.m3u8" || !got.Recording {
		t.Errorf("stream = %+v", got)
	}
}

func TestSetVODNeverPublishes(t *testing.T) {
	setupVODTestDB(t, vodStream{Model: gorm.Model{ID: 1}, Private: true})
	if err := NewStreamsDao().SetVOD(1, model.PRES, "https://edge/vod/1/PRES/playlist.m3u8", false); err != nil {
		t.Fatal(err)
	}
	var got vodStream
	if err := DB.First(&got, 1).Error; err != nil {
		t.Fatal(err)
	}
	if !got.Private || got.PlaylistUrlPRES == "" {
		t.Errorf("stream = %+v", got)
	}
}
