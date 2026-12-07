package campussync

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/TUM-Dev/gocast/model"
	"github.com/TUM-Dev/gocast/pkg/campus"
)

// contactLoads caps the courses whose contacts load at once.
const contactLoads = 4

var ErrNoImport = errors.New("course import needs the campus schedule, catalog, staff and organisations")

// ImportCourse is a course found in the schedule of GoCast's lecture halls, for an
// administrator to review before importing.
type ImportCourse struct {
	campus.Course
	Events   []ImportEvent
	Contacts []campus.Contact
}

type ImportEvent struct {
	campus.Event
	Hall model.LectureHall
}

// ImportCandidates returns the courses of the department and its sub-organisations
// with lectures in a GoCast lecture hall between from and to. Only halls with a campus
// room ID are searched.
func (s Service) ImportCandidates(ctx context.Context, from, to time.Time, departmentID string) ([]ImportCourse, error) {
	if s.Schedule == nil || s.Catalog == nil || s.Staff == nil || s.Orgs == nil {
		return nil, ErrNoImport
	}

	halls := hallsByRoom(s.Dao.LectureHallsDao.GetAllLectureHalls())
	roomIDs := slices.Collect(maps.Keys(halls))
	if len(roomIDs) == 0 {
		return nil, errors.New("no lecture hall has a campus room id")
	}

	events, err := s.Schedule.RoomEvents(ctx, roomIDs, from, to)
	if err != nil {
		return nil, fmt.Errorf("loading the room schedule: %w", err)
	}
	byCourse := map[string][]ImportEvent{}
	var courseIDs []string
	for _, e := range events {
		if !importable(e) {
			continue
		}
		hall, ok := halls[e.RoomID]
		if !ok {
			continue
		}
		if _, seen := byCourse[e.CourseID]; !seen {
			courseIDs = append(courseIDs, e.CourseID)
		}
		byCourse[e.CourseID] = append(byCourse[e.CourseID], ImportEvent{Event: e, Hall: hall})
	}
	if len(courseIDs) == 0 {
		return nil, nil
	}

	inDepartment, err := s.Orgs.Subtree(ctx, []string{departmentID})
	if err != nil {
		return nil, fmt.Errorf("loading the department's organisations: %w", err)
	}
	courses, err := s.Catalog.Courses(ctx, campus.CourseQuery{IDs: courseIDs})
	if err != nil {
		return nil, fmt.Errorf("loading the courses: %w", err)
	}

	var out []ImportCourse
	for _, c := range courses {
		if evs := byCourse[c.ID]; inDepartment[c.OrgID] && len(evs) > 0 {
			sort.Slice(evs, func(i, j int) bool { return evs[i].Start.Before(evs[j].Start) })
			out = append(out, ImportCourse{Course: c, Events: evs})
		}
	}
	// Contacts take a campus system seconds per course, so several load at once. A
	// course whose contacts fail is still offered, without them, rather than failing
	// the department's whole search.
	var g errgroup.Group
	g.SetLimit(contactLoads)
	for i := range out {
		g.Go(func() error {
			contacts, err := s.Staff.Contacts(ctx, out[i].ID)
			if err != nil {
				s.Log.Warn("can't load course contacts", "err", err, "campusID", out[i].ID)
				return nil
			}
			// Without anyone marked responsible, everyone teaching is told, as before.
			if !slices.ContainsFunc(contacts, func(c campus.Contact) bool { return c.Main }) {
				for j := range contacts {
					contacts[j].Main = true
				}
			}
			out[i].Contacts = contacts
			return nil
		})
	}
	_ = g.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].Events[0].Start.Before(out[j].Events[0].Start) })
	return out, nil
}

// hallsByRoom indexes the halls that have a campus room by it. Only one hall can have
// a room, but should two, the first is kept.
func hallsByRoom(all []model.LectureHall) map[string]model.LectureHall {
	halls := map[string]model.LectureHall{}
	for _, h := range all {
		if _, dup := halls[h.CampusRoomID]; h.CampusRoomID != "" && !dup {
			halls[h.CampusRoomID] = h
		}
	}
	return halls
}

// importable is a course's lecture that is on, and not marked by its organisers as
// one to leave unrecorded.
func importable(e campus.Event) bool {
	if e.CourseID == "" {
		return false
	}
	if e.Status != campus.EventConfirmed && e.Status != campus.EventPlanned {
		return false
	}
	return !strings.Contains(strings.ToLower(e.Comment), "videoübertragung aus")
}
