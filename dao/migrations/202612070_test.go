package migrations

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"github.com/TUM-Dev/gocast/model"
)

func TestMigrate202612070SetsOnlyUnsetKnownHalls(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.LectureHall{}))
	require.NoError(t, db.Create(&[]model.LectureHall{
		{Name: "FMI_HS1", FullName: "MI HS1"},
		{Name: "MW2001", FullName: "MW 2001", RoomID: 1},
		{Name: "mobil", FullName: "Mobil"},
	}).Error)

	require.NoError(t, Migrate202612070().Migrate(db))

	rooms := func() map[string]int {
		var halls []model.LectureHall
		require.NoError(t, db.Find(&halls).Error)
		got := map[string]int{}
		for _, h := range halls {
			got[h.Name] = h.RoomID
		}
		return got
	}
	assert.Equal(t, map[string]int{"FMI_HS1": 12325, "MW2001": 1, "mobil": 0}, rooms())

	require.NoError(t, Migrate202612070().Rollback(db))
	assert.Equal(t, map[string]int{"FMI_HS1": 0, "MW2001": 1, "mobil": 0}, rooms())
}
