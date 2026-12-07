package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// lectureHallRooms maps TUM's lecture halls, by name, to their CAMPUSonline room UID.
// The course import searches the schedule by room, so a hall without one is not
// searched. Read off each hall's recent lectures in December 2026; the halls the old
// importer's room list named.
var lectureHallRooms = map[string]int{
	"FMI_HS1":            12325,
	"FMI_HS2":            16238,
	"FMI_HS3":            30472,
	"IRH101":             62015,
	"IRH102":             62016,
	"room_00_08_038":     26925,
	"00_13_009":          26667,
	"FMI 00.07.014":      54087,
	"MW0001":             11647,
	"MW2001":             13614,
	"Galileo Audimax":    67761,
	"00.09.022":          26500,
	"Hörsaal im Galileo": 67759,
}

// Migrate202612070 sets the campus room UID of the lecture halls above. A hall whose
// room_id someone already set is left alone, and other deployments' halls don't match.
func Migrate202612070() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612070",
		Migrate: func(tx *gorm.DB) error {
			for name, room := range lectureHallRooms {
				if err := tx.Exec("UPDATE lecture_halls SET room_id = ? WHERE name = ? AND room_id = 0", room, name).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			for name, room := range lectureHallRooms {
				if err := tx.Exec("UPDATE lecture_halls SET room_id = 0 WHERE name = ? AND room_id = ?", name, room).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
