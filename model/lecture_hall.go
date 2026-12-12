package model

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"

	"gorm.io/gorm"
)

var errInvalidLectureHallLocationTag = errors.New("location tag must start with a letter, contain only letters, numbers, spaces, periods, underscores or hyphens, and not end with a hyphen")

type LectureHall struct {
	gorm.Model

	Name           string         `gorm:"not null"`            // Human-readable name shown in the UI.
	LocationTag    string         `gorm:"not null;default:''"` // Recorder-safe location included in the iCal feed.
	FullName       string         `gorm:"not null"`            // e.g. '5613.EG.009A (00.13.009A, Seminarraum), Boltzmannstr. 3(5613), 85748 Garching b. München'
	StreamProtocol StreamProtocol `gorm:"not null; default:1"` // 1 = rtsp, 2 = srt
	CombIP         string
	PresIP         string
	CamIP          string
	CameraIP       string     // ip of the actual camera (not smp)
	CameraType     CameraType `gorm:"not null; default:1"`
	Streams        []Stream
	CameraPresets  []CameraPreset
	// CampusRoomID is the room's ID in the campus management system. The course import
	// searches the schedule of these rooms and matches its lectures to halls by it.
	CampusRoomID string `gorm:"size:64;not null;default:'';index"`
	PwrCtrlIp    string // power control api for red live light
	ExternalURL  string

	// Legacy is true if a stream is handled by a worker, false if handled by a runner.
	// todo: remove with worker code
	Legacy bool `gorm:"not null; default:true"`
}

// ValidateLectureHallLocationTag checks the location format accepted by Extron recorders.
func ValidateLectureHallLocationTag(tag string) error {
	if len(tag) == 0 || !isASCIIAlpha(tag[0]) {
		return errInvalidLectureHallLocationTag
	}
	for i := 1; i < len(tag); i++ {
		char := tag[i]
		if !isASCIIAlpha(char) && (char < '0' || char > '9') && char != ' ' && char != '.' && char != '_' && char != '-' {
			return errInvalidLectureHallLocationTag
		}
	}
	if tag[len(tag)-1] == '-' {
		return errInvalidLectureHallLocationTag
	}
	return nil
}

func isASCIIAlpha(char byte) bool {
	return char >= 'A' && char <= 'Z' || char >= 'a' && char <= 'z'
}

type StreamProtocol uint

const (
	RTSP StreamProtocol = iota + 1
	SRT
)

type CameraType uint

const (
	Axis CameraType = iota + 1
	Panasonic
	Sony_SRG_A40
)

func (l *LectureHall) NumSources() int {
	num := 0
	if l.CombIP != "" {
		num++
	}
	if l.PresIP != "" {
		num++
	}
	if l.CamIP != "" {
		num++
	}
	return num
}

type LectureHallDTO struct {
	ID          uint
	Name        string
	ExternalURL string
}

func (l *LectureHall) ToDTO() *LectureHallDTO {
	if l == nil {
		return nil
	}
	return &LectureHallDTO{
		ID:          l.ID,
		Name:        l.Name,
		ExternalURL: l.ExternalURL,
	}
}

// BeforeSave returns an error if either source is invalid.
func (l *LectureHall) BeforeSave(*gorm.DB) error {
	// The Axis camera is optional - halls without one (VMP backed ones, for example)
	// leave it empty - but an address that is set has to be a valid one.
	if l.CameraIP != "" {
		if _, err := netip.ParseAddr(l.CameraIP); err != nil {
			return fmt.Errorf("invalid camera IP address: %s", l.CameraIP)
		}
	}
	u, err := url.Parse(l.CombIP)
	if err != nil {
		return fmt.Errorf("invalid comb URL: %w", err)
	}
	l.CombIP = u.String() // save parsed (and urlencoded) URL to database

	u, err = url.Parse(l.CamIP)
	if err != nil {
		return fmt.Errorf("invalid cam URL: %w", err)
	}
	l.CamIP = u.String()

	u, err = url.Parse(l.PresIP)
	if err != nil {
		return fmt.Errorf("invalid pres URL: %w", err)
	}
	l.PresIP = u.String()
	return nil
}
