package dao

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"

	"github.com/TUM-Dev/gocast/dao/migrations"
)

type migrator struct {
	migrationsBeforeAutoMigrate []*gormigrate.Migration
	migrationsAfterAutoMigrate  []*gormigrate.Migration
}

// RunBefore executes migrations before the auto-migration
func (m migrator) RunBefore(db *gorm.DB) error {
	mig := gormigrate.New(db, gormigrate.DefaultOptions, m.migrationsBeforeAutoMigrate)
	return mig.Migrate()
}

// RunAfter executes migrations after the auto-migration
func (m migrator) RunAfter(db *gorm.DB) error {
	mig := gormigrate.New(db, gormigrate.DefaultOptions, m.migrationsAfterAutoMigrate)
	return mig.Migrate()
}

func newMigrator() *migrator {
	return &migrator{
		migrationsBeforeAutoMigrate: []*gormigrate.Migration{
			migrations.Migrate202609170(),
		},
		migrationsAfterAutoMigrate: []*gormigrate.Migration{
			migrations.Migrate202210080(),
			migrations.Migrate202201280(),
			migrations.Migrate202207240(),
			migrations.Migrate202208110(),
			migrations.Migrate202210270(),
			migrations.Migrate202212010(),
			migrations.Migrate202212020(),
			migrations.Migrate202301006(),
			migrations.Migrate202610170(),
			migrations.Migrate202610250(),
			migrations.Migrate202610300(),
			migrations.Migrate202610310(),
			migrations.Migrate202611150(),
			migrations.Migrate202612070(),
			migrations.Migrate202612120(),
		},
	}
}
