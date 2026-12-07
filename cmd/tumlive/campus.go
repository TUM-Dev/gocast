package main

import (
	"log/slog"
	"os"
	"sync"

	"github.com/TUM-Dev/gocast/dao"
	"github.com/TUM-Dev/gocast/pkg/campus/campusonline"
	"github.com/TUM-Dev/gocast/pkg/campus/campussync"
	"github.com/TUM-Dev/gocast/tools"
)

// campusSync is shared by the API and the cron jobs, so they hold one OAuth token.
// Without credentials it has no capabilities: course search still reads what an
// earlier prefetch stored, and the rest is off.
var campusSync = sync.OnceValue(func() campussync.Service {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug})).With("service", "campus")
	s := campussync.Service{Dao: dao.NewDaoWrapper(), Log: log}
	if orgs := tools.Cfg.Campus.RelevantOrgs; orgs != nil {
		s.RelevantOrgs = *orgs
	}
	client, err := campusonline.New(campusonline.Config{
		BaseURL:      tools.Cfg.Campus.BaseURL,
		ClientID:     tools.Cfg.Campus.ClientID,
		ClientSecret: tools.Cfg.Campus.ClientSecret,
		Location:     tools.Loc,
	})
	if err != nil {
		log.Warn("campus features are off", "reason", err)
		return s
	}
	s.Catalog, s.Schedule, s.Enrollments, s.Staff, s.Orgs = client, client, client, client, client
	return s
})
