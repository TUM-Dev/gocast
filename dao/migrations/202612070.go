package migrations

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// lectureHallRooms maps TUM's lecture halls, by name, to their CAMPUSonline room UID.
// Read off each hall's recent lectures in December 2026; the halls the old importer's
// room list named.
var lectureHallRooms = map[string]string{
	"FMI_HS1":            "12325",
	"FMI_HS2":            "16238",
	"FMI_HS3":            "30472",
	"IRH101":             "62015",
	"IRH102":             "62016",
	"room_00_08_038":     "26925",
	"00_13_009":          "26667",
	"FMI 00.07.014":      "54087",
	"MW0001":             "11647",
	"MW2001":             "13614",
	"Galileo Audimax":    "67761",
	"00.09.022":          "26500",
	"Hörsaal im Galileo": "67759",
}

// Migrate202612070 sets campus_room_id, which replaces the integer room_id: first from
// a room_id someone set, then from the halls above. Other deployments' halls don't
// match. room_id stays, unused, as AutoMigrate never drops a column.
func Migrate202612070() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "202612070",
		Migrate: func(tx *gorm.DB) error {
			// A database created after room_id left the model never had it.
			if tx.Migrator().HasColumn("lecture_halls", "room_id") {
				if err := tx.Exec("UPDATE lecture_halls SET campus_room_id = CAST(room_id AS CHAR) WHERE room_id <> 0 AND campus_room_id = ''").Error; err != nil {
					return err
				}
			}
			for name, room := range lectureHallRooms {
				if err := tx.Exec("UPDATE lecture_halls SET campus_room_id = ? WHERE name = ? AND campus_room_id = ''", room, name).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec("UPDATE lecture_halls SET campus_room_id = ''").Error
		},
	}
}
