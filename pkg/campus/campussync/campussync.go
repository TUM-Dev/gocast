// Package campussync keeps GoCast's courses in step with a campus management system:
// enrolments, lectures, the course list for course creation, and the schedule an
// administrator imports courses from. It works on the pkg/campus interfaces, so it does
// not depend on which system is behind them.
package campussync

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"uuid"

	meilisearch "github.com/meilisearch/meilisearch-go"

	"github.com/TUM-Dev/gocast/dao"
	"github.com/TUM-Dev/gocast/model"
	"github.com/TUM-Dev/gocast/model/search"
	"github.com/TUM-Dev/gocast/pkg/campus"
	"github.com/TUM-Dev/gocast/tools"
	"github.com/TUM-Dev/gocast/tools/tum"
)

// allOrgs in RelevantOrgs lifts the organisation filter.
const allOrgs = "0"

// Service is safe for concurrent use. A nil capability turns off what needs it.
type Service struct {
	Dao         dao.DaoWrapper
	Catalog     campus.Catalog
	Schedule    campus.Schedule
	Enrollments campus.Enrollments
	Staff       campus.Staff
	Orgs        campus.Orgs
	// RelevantOrgs limits the course list to these organisations and their children.
	RelevantOrgs []string
	Log          *slog.Logger
}

// FetchCourses updates the enrolments of the current semester's courses.
func (s Service) FetchCourses() {
	ctx := context.Background()
	y, t := tum.GetCurrentSemester()
	courses, err := s.Dao.CoursesDao.GetAllCoursesWithTUMIDFromSemester(ctx, y, t)
	if err != nil {
		s.Log.Error("can't get courses with a campus id", "err", err)
		return
	}
	s.SyncEnrollments(ctx, courses)
}

// SyncEnrollments adds each course's confirmed participants to it. Nobody is removed:
// a participant who deregisters keeps access, as before.
func (s Service) SyncEnrollments(ctx context.Context, courses []model.Course) {
	if s.Enrollments == nil {
		return
	}
	for _, course := range courses {
		people, err := s.Enrollments.Participants(ctx, course.TUMOnlineIdentifier)
		if err != nil {
			s.Log.Error("can't get participants", "err", err, "course", course.ID, "campusID", course.TUMOnlineIdentifier)
			continue
		}
		// Users are keyed by matriculation number, so those without one can't be matched.
		ids := make([]string, 0, len(people))
		for _, p := range people {
			if p.MatriculationNumber != "" {
				ids = append(ids, p.MatriculationNumber)
			}
		}
		s.Log.Debug("adding users to course", "course", course.ID, "nUsers", len(ids))
		if err := s.Dao.UsersDao.AddUsersToCourseByTUMIDs(ids, course.ID); err != nil {
			s.Log.Error("can't add users to course", "err", err, "course", course.ID)
		}
	}
}

// SyncEvents creates a stream for each of the course's confirmed or planned lectures
// that has none yet, and deletes the streams of cancelled or moved ones. A moved
// lecture comes back as its successor. With assignHalls, a new stream is in the hall
// with the lecture's campus room, so it is recorded; otherwise, or if no hall has the
// room, it is in none until someone assigns one.
func (s Service) SyncEvents(ctx context.Context, course model.Course, assignHalls bool) error {
	if s.Schedule == nil {
		return nil
	}
	events, err := s.Schedule.CourseEvents(ctx, course.TUMOnlineIdentifier)
	if err != nil {
		return err
	}

	var gone []uint
	var active []campus.Event
	var roomIDs []string
	for _, e := range events {
		switch e.Status {
		case campus.EventConfirmed, campus.EventPlanned:
			active = append(active, e)
			roomIDs = append(roomIDs, e.RoomID)
		case campus.EventCancelled, campus.EventRescheduled:
			if id, ok := eventID(e); ok {
				gone = append(gone, id)
			}
		}
	}
	s.Dao.StreamsDao.DeleteStreamsWithTumID(gone)

	// Room names only label the stream; without them it is still worth creating.
	rooms := map[string]campus.Room{}
	if found, err := s.Schedule.Rooms(ctx, roomIDs); err != nil {
		s.Log.Warn("can't get rooms", "err", err, "course", course.ID)
	} else {
		for _, r := range found {
			rooms[r.ID] = r
		}
	}

	var halls map[string]model.LectureHall
	if assignHalls {
		halls = hallsByRoom(s.Dao.LectureHallsDao.GetAllLectureHalls())
	}
	for _, e := range active {
		id, ok := eventID(e)
		if !ok {
			continue
		}
		if _, err := s.Dao.StreamsDao.GetStreamByTumOnlineID(ctx, id); err == nil {
			continue
		}
		room := rooms[e.RoomID]
		course.Streams = append(course.Streams, model.Stream{
			CourseID:               course.ID,
			Start:                  e.Start,
			End:                    e.End,
			RoomName:               room.Name,
			RoomCode:               room.Code,
			LectureHallID:          halls[e.RoomID].ID,
			ScheduledLectureHallID: halls[e.RoomID].ID,
			TUMOnlineEventID:       id,
			StreamKey:              strings.ReplaceAll(uuid.NewV4().String(), "-", ""),
		})
	}
	return s.Dao.CoursesDao.UpdateCourse(ctx, course)
}

// eventID is the event's ID as streams store it, which only fits numeric IDs.
func eventID(e campus.Event) (uint, bool) {
	id, err := strconv.ParseUint(e.ID, 10, 64)
	return uint(id), err == nil
}

// SyncCourse fetches a new course's lectures and enrolments in the background. Putting
// the lectures in their halls schedules their recording, so that is left to the
// creators who may decide it: see mayAssignHalls.
func (s Service) SyncCourse(course model.Course, creator model.User) {
	go func() {
		ctx := context.Background()
		if err := s.SyncEvents(ctx, course, s.mayAssignHalls(ctx, course, creator)); err != nil {
			s.Log.Error("can't sync lectures", "err", err, "course", course.ID)
		}
		s.SyncEnrollments(ctx, []model.Course{course})
	}()
}

// mayAssignHalls is whether creator decides that course is recorded: an administrator
// does, and so does someone the campus system lists as one of its lecturers. Anyone else
// could otherwise schedule recordings for any course they know the ID of.
func (s Service) mayAssignHalls(ctx context.Context, course model.Course, creator model.User) bool {
	if creator.Can(model.PermAdministerServer) {
		return true
	}
	if s.Staff == nil || creator.LrzID == "" {
		return false
	}
	contacts, err := s.Staff.Contacts(ctx, course.TUMOnlineIdentifier)
	if err != nil {
		s.Log.Warn("can't load course contacts, leaving lectures without halls", "err", err, "course", course.ID)
		return false
	}
	return slices.ContainsFunc(contacts, func(c campus.Contact) bool {
		return c.Lecturer && strings.EqualFold(c.Username, creator.LrzID)
	})
}

// PrefetchCourses copies this and next semester's courses of the relevant
// organisations into the search backend, for course creation to search.
func (s Service) PrefetchCourses() {
	if s.Catalog == nil || len(s.RelevantOrgs) == 0 {
		return
	}
	client, err := tools.Cfg.GetMeiliClient()
	if err != nil {
		s.Log.Info("skipping course prefetching", "reason", err)
		return
	}
	ctx := context.Background()

	var inOrgs map[string]bool
	if !slices.Contains(s.RelevantOrgs, allOrgs) {
		if s.Orgs == nil {
			return
		}
		if inOrgs, err = s.Orgs.Subtree(ctx, s.RelevantOrgs); err != nil {
			s.Log.Error("can't get the relevant organisations", "err", err)
			return
		}
	}

	y, t := tum.GetCurrentSemester()
	current := campus.Semester{Year: y, Term: t}
	var docs []search.PrefetchedCourse
	for _, semester := range []campus.Semester{current, nextSemester(current)} {
		courses, err := s.Catalog.Courses(ctx, campus.CourseQuery{Semester: semester})
		if err != nil {
			s.Log.Error("can't get courses", "err", err, "semester", semester)
			continue
		}
		for _, c := range courses {
			if inOrgs != nil && !inOrgs[c.OrgID] {
				continue
			}
			docs = append(docs, search.PrefetchedCourse{
				CourseID: c.ID,
				Name:     c.Title,
				Year:     c.Semester.Year,
				Term:     c.Semester.Term,
			})
		}
	}
	if len(docs) == 0 {
		return
	}
	primaryKey := "courseID"
	if _, err := client.Index("PREFETCHED_COURSES").AddDocuments(&docs, &meilisearch.DocumentOptions{PrimaryKey: &primaryKey}); err != nil {
		s.Log.Error("can't add prefetched courses to meili", "err", err)
		return
	}
	s.Log.Info("prefetched courses", "count", len(docs))
}

func nextSemester(s campus.Semester) campus.Semester {
	if s.Term == "W" {
		return campus.Semester{Year: s.Year + 1, Term: "S"}
	}
	return campus.Semester{Year: s.Year, Term: "W"}
}

// SearchCourses searches the courses PrefetchCourses stored.
func (s Service) SearchCourses(q string, limit int64) ([]search.PrefetchedCourse, error) {
	client, err := tools.Cfg.GetMeiliClient()
	if err != nil {
		return nil, fmt.Errorf("connecting to the search backend: %w", err)
	}

	resp, err := client.Index("PREFETCHED_COURSES").Search(q, &meilisearch.SearchRequest{Limit: limit})
	if err != nil {
		return nil, fmt.Errorf("searching prefetched courses: %w", err)
	}

	var res []search.PrefetchedCourse
	if err := resp.Hits.Decode(&res); err != nil {
		return nil, fmt.Errorf("reading prefetched courses: %w", err)
	}
	return res, nil
}
