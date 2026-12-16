package migrations

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestMigrate202612160SchedulesLecturesInTheirHall(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	// model.Stream's FULLTEXT indexes are MySQL's, so only the columns touched.
	require.NoError(t, db.Exec("CREATE TABLE streams (id integer PRIMARY KEY, lecture_hall_id integer, scheduled_lecture_hall_id integer)").Error)
	require.NoError(t, db.Exec("INSERT INTO streams VALUES (1, 3, NULL), (2, NULL, NULL), (3, 3, 5)").Error)

	require.NoError(t, Migrate202612160().Migrate(db))

	type row struct {
		ID                     uint
		ScheduledLectureHallID *uint
	}
	var rows []row
	require.NoError(t, db.Raw("SELECT id, scheduled_lecture_hall_id FROM streams ORDER BY id").Scan(&rows).Error)
	got := map[uint]uint{}
	for _, r := range rows {
		if r.ScheduledLectureHallID != nil {
			got[r.ID] = *r.ScheduledLectureHallID
		}
	}
	assert.Equal(t, map[uint]uint{1: 3, 3: 5}, got)
}
