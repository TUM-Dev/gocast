package apiv2

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"

	protobuf "github.com/TUM-Dev/gocast/apiv2/protobuf/server"
	"github.com/TUM-Dev/gocast/dao"
	"github.com/TUM-Dev/gocast/mock_dao"
	"github.com/TUM-Dev/gocast/model"
	"github.com/TUM-Dev/gocast/pkg/campus"
	"github.com/TUM-Dev/gocast/pkg/campus/campussync"
)

// fakeCourseImporter stands in for campussync.Service, which reaches TUMonline.
type fakeCourseImporter struct {
	courses []campussync.ImportCourse
	err     error

	gotDepartment string
}

func (f *fakeCourseImporter) ImportCandidates(_ context.Context, _, _ time.Time, departmentID string) ([]campussync.ImportCourse, error) {
	f.gotDepartment = departmentID
	return f.courses, f.err
}

func TestSearchCourseImportSchedule(t *testing.T) {
	from := timestamppb.New(time.Date(2025, 10, 1, 0, 0, 0, 0, time.UTC))
	to := timestamppb.New(time.Date(2025, 10, 8, 0, 0, 0, 0, time.UTC))

	t.Run("rejects a request missing the date range", func(t *testing.T) {
		api := &API{log: slog.Default(), courseImporter: &fakeCourseImporter{}}

		_, err := api.SearchCourseImportSchedule(context.Background(), &protobuf.CourseImportSearchRequest{DepartmentId: 53598})
		if err == nil {
			t.Fatal("a missing date range was not rejected")
		}
	})

	t.Run("rejects a request missing the department", func(t *testing.T) {
		api := &API{log: slog.Default(), courseImporter: &fakeCourseImporter{}}

		_, err := api.SearchCourseImportSchedule(context.Background(), &protobuf.CourseImportSearchRequest{From: from, To: to})
		if err == nil {
			t.Fatal("a missing department id was not rejected")
		}
	})

	t.Run("surfaces a TUMonline failure instead of returning an empty page", func(t *testing.T) {
		// The v1 handler this replaces logged this error and returned, leaving the
		// caller waiting on a response that never came. That bug is what this guards.
		api := &API{log: slog.Default(), courseImporter: &fakeCourseImporter{err: errors.New("TUMonline is down")}}

		_, err := api.SearchCourseImportSchedule(context.Background(), &protobuf.CourseImportSearchRequest{
			From: from, To: to, DepartmentId: 53598,
		})
		if err == nil {
			t.Fatal("a failed schedule fetch was not reported as an error")
		}
	})

	t.Run("answers 503 without a configured campus", func(t *testing.T) {
		api := &API{log: slog.Default()}

		_, err := api.SearchCourseImportSchedule(context.Background(), &protobuf.CourseImportSearchRequest{
			From: from, To: to, DepartmentId: 53598,
		})
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("err = %v, want Unavailable", err)
		}
	})

	t.Run("returns the courses found in the schedule", func(t *testing.T) {
		importer := &fakeCourseImporter{courses: []campussync.ImportCourse{{
			Course: campus.Course{ID: "42", Title: "Grundlagen", Language: "de"},
			Events: []campussync.ImportEvent{{
				Event: campus.Event{ID: "1", Start: time.Now(), End: time.Now().Add(time.Hour)},
				Hall:  model.LectureHall{Model: gorm.Model{ID: 7}, FullName: "MI HS1"},
			}},
			Contacts: []campus.Contact{{
				Person: campus.Person{GivenName: "Ada", Surname: "Lovelace", Email: "ada@example.com"},
				Main:   true,
			}},
		}}}
		api := &API{log: slog.Default(), courseImporter: importer}

		resp, err := api.SearchCourseImportSchedule(context.Background(), &protobuf.CourseImportSearchRequest{
			From: from, To: to, DepartmentId: 53598,
		})
		if err != nil {
			t.Fatalf("SearchCourseImportSchedule: %v", err)
		}
		if importer.gotDepartment != "53598" {
			t.Errorf("department = %q, want 53598", importer.gotDepartment)
		}
		if len(resp.GetCourses()) != 1 {
			t.Fatalf("got %d courses, want 1", len(resp.GetCourses()))
		}
		course := resp.GetCourses()[0]
		if course.GetTitle() != "Grundlagen" || course.GetCourseId() != 42 || course.GetLanguage() != "de" {
			t.Errorf("got %+v", course)
		}
		if !course.GetImport() {
			t.Error("a freshly found course should default to selected for import")
		}
		if course.GetSlug() != "42" {
			t.Errorf("slug = %q, want the course id %q", course.GetSlug(), "42")
		}
		if len(course.GetEvents()) != 1 || len(course.GetContacts()) != 1 {
			t.Fatalf("events/contacts were not carried over: %+v", course)
		}
		if ev := course.GetEvents()[0]; ev.GetRoomName() != "MI HS1" || ev.GetLectureHallId() != 7 {
			t.Errorf("event = %+v, want the hall's full name and id", ev)
		}
		if c := course.GetContacts()[0]; c.GetFirstName() != "Ada" || !c.GetMainContact() {
			t.Errorf("contact = %+v", c)
		}
	})
}

func TestImportCourseImportCourses(t *testing.T) {
	ctxWithUser := func(u *model.User) context.Context {
		return context.WithValue(context.Background(), callerKey{}, &caller{user: u})
	}
	admin := &model.User{Model: gorm.Model{ID: 1}, Name: "Admin"}

	t.Run("rejects a bad term", func(t *testing.T) {
		api := &API{log: slog.Default()}

		_, err := api.ImportCourseImportCourses(ctxWithUser(admin), &protobuf.CourseImportRequest{Year: 2025, Term: "X"})
		if err == nil {
			t.Fatal("an invalid term was not rejected")
		}
	})

	t.Run("rejects a missing year", func(t *testing.T) {
		api := &API{log: slog.Default()}

		_, err := api.ImportCourseImportCourses(ctxWithUser(admin), &protobuf.CourseImportRequest{Term: "W"})
		if err == nil {
			t.Fatal("a missing year was not rejected")
		}
	})

	t.Run("skips courses not marked for import", func(t *testing.T) {
		api := &API{log: slog.Default(), dao: dao.DaoWrapper{
			AuditDao: auditSink(t),
		}}

		resp, err := api.ImportCourseImportCourses(ctxWithUser(admin), &protobuf.CourseImportRequest{
			Year: 2025, Term: "W",
			Courses: []*protobuf.CourseImportCourse{{Title: "Skipped", Import: false}},
		})
		if err != nil {
			t.Fatalf("ImportCourseImportCourses: %v", err)
		}
		if len(resp.GetResults()) != 0 {
			t.Fatalf("a course not marked for import was still reported: %+v", resp.GetResults())
		}
	})

	t.Run("reports one course's failure without dropping another's success", func(t *testing.T) {
		// The behaviour the v1 handler lacked: it concatenated every error into one
		// string and 500'd the whole batch, so a single bad course hid every other
		// result from the caller.
		ctrl := gomock.NewController(t)
		coursesMock := mock_dao.NewMockCoursesDao(ctrl)
		coursesMock.EXPECT().CreateCourse(gomock.Any(), gomock.Any(), gomock.Any()).Return(errors.New("duplicate slug")).Times(1)
		coursesMock.EXPECT().CreateCourse(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)

		api := &API{log: slog.Default(), dao: dao.DaoWrapper{
			AuditDao:   auditSink(t),
			CoursesDao: coursesMock}}

		resp, err := api.ImportCourseImportCourses(ctxWithUser(admin), &protobuf.CourseImportRequest{
			Year: 2025, Term: "W",
			Courses: []*protobuf.CourseImportCourse{
				{Title: "Broken", Slug: "broken", Import: true},
				{Title: "Fine", Slug: "fine", Import: true},
			},
		})
		if err != nil {
			t.Fatalf("ImportCourseImportCourses: %v", err)
		}
		if len(resp.GetResults()) != 2 {
			t.Fatalf("got %d results, want 2", len(resp.GetResults()))
		}
		if resp.GetResults()[0].GetSuccess() || resp.GetResults()[0].GetError() == "" {
			t.Errorf("the failing course should report success=false with its error: %+v", resp.GetResults()[0])
		}
		if !resp.GetResults()[1].GetSuccess() {
			t.Errorf("the course after a failing one should still succeed: %+v", resp.GetResults()[1])
		}
	})

	t.Run("creates each stream in the hall the event names, and none for an unknown hall", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		lectureHallMock := mock_dao.NewMockLectureHallsDao(ctrl)
		lectureHallMock.EXPECT().GetLectureHallByID(uint(7)).
			Return(model.LectureHall{Model: gorm.Model{ID: 7}}, nil).Times(1)
		lectureHallMock.EXPECT().GetLectureHallByID(uint(99)).
			Return(model.LectureHall{}, gorm.ErrRecordNotFound).Times(1)
		coursesMock := mock_dao.NewMockCoursesDao(ctrl)
		coursesMock.EXPECT().CreateCourse(gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(_ context.Context, c *model.Course, _ bool) error {
				if len(c.Streams) != 1 || c.Streams[0].LectureHallID != 7 || c.Streams[0].RoomName != "MI HS1" {
					t.Errorf("want one stream in hall 7, got %+v", c.Streams)
				}
				return nil
			}).Times(1)

		api := &API{log: slog.Default(), dao: dao.DaoWrapper{
			AuditDao:   auditSink(t),
			CoursesDao: coursesMock, LectureHallsDao: lectureHallMock}}

		resp, err := api.ImportCourseImportCourses(ctxWithUser(admin), &protobuf.CourseImportRequest{
			Year: 2025, Term: "W",
			Courses: []*protobuf.CourseImportCourse{{
				Title: "Course", Slug: "course", Import: true,
				Events: []*protobuf.CourseImportEvent{
					{RoomName: "MI HS1", LectureHallId: 7, Import: true},
					{RoomName: "Gone", LectureHallId: 99, Import: true},
				},
			}},
		})
		if err != nil {
			t.Fatalf("ImportCourseImportCourses: %v", err)
		}
		if !resp.GetResults()[0].GetSuccess() {
			t.Errorf("the course should still import without the one unresolvable event: %+v", resp.GetResults()[0])
		}
	})
}
