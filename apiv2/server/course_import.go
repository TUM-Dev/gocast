package apiv2

import (
	"bytes"
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strconv"
	"strings"
	"time"
	"uuid"

	"google.golang.org/protobuf/types/known/timestamppb"

	e "github.com/TUM-Dev/gocast/apiv2/errors"
	protobuf "github.com/TUM-Dev/gocast/apiv2/protobuf/server"
	"github.com/TUM-Dev/gocast/model"
	"github.com/TUM-Dev/gocast/pkg/campus/campussync"
	"github.com/TUM-Dev/gocast/tools"
	"github.com/TUM-Dev/gocast/tools/tum"
)

//go:embed template
var courseImportTemplateFS embed.FS

// CourseImporter finds the courses to offer for import in the campus schedule of
// GoCast's lecture halls. campussync.Service satisfies it; tests stand in a fake.
type CourseImporter interface {
	ImportCandidates(ctx context.Context, from, to time.Time, departmentID string) ([]campussync.ImportCourse, error)
}

// WithCourseImporter enables the course import search. Without it the search answers 503.
func WithCourseImporter(i CourseImporter) Option {
	return func(a *API) { a.courseImporter = i }
}

var errNoCourseImport = errors.New("course import is not configured")

// SearchCourseImportSchedule finds the department's courses with lectures in GoCast's
// lecture halls in the given date range, with their contacts and language, for an
// administrator to review before importing.
func (a *API) SearchCourseImportSchedule(ctx context.Context, req *protobuf.CourseImportSearchRequest) (*protobuf.CourseImportSearchResponse, error) {
	if req.GetFrom() == nil || req.GetTo() == nil {
		return nil, e.WithStatus(http.StatusBadRequest, errors.New("both from and to are required"))
	}
	if req.GetDepartmentId() == 0 {
		return nil, e.WithStatus(http.StatusBadRequest, errors.New("a department id is required"))
	}
	if a.courseImporter == nil {
		return nil, e.WithStatus(http.StatusServiceUnavailable, errNoCourseImport)
	}

	courses, err := a.courseImporter.ImportCandidates(ctx, req.GetFrom().AsTime(), req.GetTo().AsTime(), strconv.Itoa(int(req.GetDepartmentId())))
	if err != nil {
		a.log.Error("can't load the course import schedule", "err", err)
		return nil, e.WithStatus(http.StatusBadGateway, fmt.Errorf("loading the schedule from TUMonline: %w", err))
	}

	out := make([]*protobuf.CourseImportCourse, 0, len(courses))
	for _, course := range courses {
		out = append(out, courseImportCourseMessage(course))
	}
	return &protobuf.CourseImportSearchResponse{Courses: out}, nil
}

func courseImportCourseMessage(course campussync.ImportCourse) *protobuf.CourseImportCourse {
	events := make([]*protobuf.CourseImportEvent, 0, len(course.Events))
	for _, event := range course.Events {
		events = append(events, &protobuf.CourseImportEvent{
			Start:         timestamppb.New(event.Start),
			End:           timestamppb.New(event.End),
			RoomName:      event.Hall.FullName,
			Comment:       event.Comment,
			EventId:       event.ID,
			Import:        true,
			LectureHallId: uint32(event.Hall.ID),
		})
	}
	contacts := make([]*protobuf.CourseImportContact, 0, len(course.Contacts))
	for _, contact := range course.Contacts {
		contacts = append(contacts, &protobuf.CourseImportContact{
			FirstName:   contact.GivenName,
			LastName:    contact.Surname,
			Email:       contact.Email,
			Role:        contact.Role,
			MainContact: contact.Main,
		})
	}
	courseID, _ := strconv.ParseInt(course.ID, 10, 32)
	return &protobuf.CourseImportCourse{
		Title: course.Title,
		// Default to the TUMonline course id, as the v1 page did since d04e1806. Admins
		// can edit it before importing.
		Slug:     course.ID,
		CourseId: int32(courseID),
		Language: course.Language,
		Import:   true,
		Events:   events,
		Contacts: contacts,
	}
}

// ImportCourseImportCourses creates a course and its streams for each selected course,
// then emails its main contact an activation (or opt-out) link. A failure importing
// one course does not stop the others; the response reports each outcome so nothing
// is silently dropped, unlike the v1 handler this replaces, which concatenated errors
// into one string and either 500'd every course or reported none at all.
func (a *API) ImportCourseImportCourses(ctx context.Context, req *protobuf.CourseImportRequest) (*protobuf.CourseImportResponse, error) {
	if req.GetTerm() != "W" && req.GetTerm() != "S" {
		return nil, e.WithStatus(http.StatusBadRequest, errors.New("term must be 'W' or 'S'"))
	}
	if req.GetYear() == 0 {
		return nil, e.WithStatus(http.StatusBadRequest, errors.New("a year is required"))
	}

	currentUser, err := a.getCurrent(ctx)
	if err != nil {
		return nil, e.WithStatus(http.StatusUnauthorized, err)
	}

	results := make([]*protobuf.CourseImportResult, 0, len(req.GetCourses()))
	var imported []string
	for _, courseReq := range req.GetCourses() {
		if !courseReq.GetImport() {
			continue
		}
		if err := a.importOneCourse(ctx, courseReq, currentUser, int(req.GetYear()), req.GetTerm(), req.GetOptIn()); err != nil {
			results = append(results, &protobuf.CourseImportResult{
				Title: courseReq.GetTitle(), Success: false, Error: err.Error(),
			})
			continue
		}
		imported = append(imported, courseReq.GetTitle())
		results = append(results, &protobuf.CourseImportResult{Title: courseReq.GetTitle(), Success: true})
	}

	// One entry for the whole import rather than one per course: an import is a single
	// action, and hundreds of rows would bury the rest of the log.
	if len(imported) > 0 {
		a.audit(ctx, model.AuditCourseCreate, fmt.Sprintf("imported %d courses (%d, %s): '%s'",
			len(imported), req.GetYear(), req.GetTerm(), strings.Join(imported, "', '")))
	}
	return &protobuf.CourseImportResponse{Results: results}, nil
}

func (a *API) importOneCourse(
	ctx context.Context,
	courseReq *protobuf.CourseImportCourse,
	currentUser *model.User,
	year int,
	term string,
	optIn bool,
) error {
	token := strings.ReplaceAll(uuid.NewV4().String(), "-", "")[:15]
	language := sql.NullString{}
	if courseReq.GetLanguage() == "de" || courseReq.GetLanguage() == "en" {
		language.Valid = true
		language.String = courseReq.GetLanguage()
	}

	course := model.Course{
		UserID:              currentUser.ID,
		Name:                courseReq.GetTitle(),
		Slug:                courseReq.GetSlug(),
		Year:                year,
		TeachingTerm:        term,
		TUMOnlineIdentifier: fmt.Sprintf("%d", courseReq.GetCourseId()),
		VODEnabled:          false,
		DownloadsEnabled:    false,
		ChatEnabled:         false,
		Visibility:          "loggedin",
		Token:               token,
		Language:            language,
	}

	var streams []model.Stream
	for _, event := range courseReq.GetEvents() {
		if !event.GetImport() {
			continue
		}
		lectureHall, err := a.dao.LectureHallsDao.GetLectureHallByID(uint(event.GetLectureHallId()))
		if err != nil {
			a.log.Error("no lecture hall found for course import event", "hall", event.GetLectureHallId(), "err", err)
			continue
		}
		var eventID uint
		if id, err := strconv.Atoi(event.GetEventId()); err == nil {
			eventID = uint(id)
		}
		streams = append(streams, model.Stream{
			Start:            event.GetStart().AsTime(),
			End:              event.GetEnd().AsTime(),
			RoomName:         event.GetRoomName(),
			LectureHallID:    lectureHall.ID,
			StreamKey:        strings.ReplaceAll(uuid.NewV4().String(), "-", "")[:15],
			TUMOnlineEventID: eventID,
		})
	}
	course.Streams = streams

	// !optIn: for an opt-out course, the row is created live (kept) rather than
	// soft-deleted until someone activates it -- matches CreateCourse's keep parameter
	// in the v1 handler this replaces.
	if err := a.dao.CoursesDao.CreateCourse(ctx, &course, !optIn); err != nil {
		return fmt.Errorf("creating the course: %w", err)
	}

	var admins []*model.User
	for _, contact := range courseReq.GetContacts() {
		if !contact.GetMainContact() {
			continue
		}
		user, err := tum.FindUserWithEmail(contact.GetEmail())
		if err != nil || user == nil {
			a.log.Error("can't find user for course import contact", "email", contact.GetEmail(), "err", err)
			continue
		}
		// Wait a bit, otherwise LDAP locks us out -- carried over from the v1 handler.
		time.Sleep(time.Millisecond * 200)
		user.Name = contact.GetFirstName() + " " + contact.GetLastName()
		user.Role = model.LecturerType
		if err := a.dao.UsersDao.UpsertUser(user); err != nil {
			a.log.Error("can't upsert user for course import contact", "err", err)
			continue
		}
		admins = append(admins, user)
	}

	for _, admin := range admins {
		if err := a.dao.CoursesDao.AddAdminToCourse(admin.ID, course.ID); err != nil {
			a.log.Error("can't add admin to imported course", "err", err)
		}
		subject := fmt.Sprintf("Vorlesungsstreams %s | Lecture streaming %s", course.Name, course.Name)
		if err := a.notifyCourseImported(ctx, courseImportMailData{
			Name: admin.Name, Course: course, Users: admins, OptIn: optIn,
		}, admin.Email.String, subject); err != nil {
			a.log.Error("can't send course import email", "course", course.Name, "email", admin.Email.String, "err", err)
		}
		// A tenth of a second delay, being nice to our mailrelay -- carried over from
		// the v1 handler.
		time.Sleep(time.Millisecond * 100)
	}

	return nil
}

// courseImportMailData feeds apiv2/server/template/mail-course-registered.gotemplate,
// the invitation sent to a newly-imported course's main contact.
type courseImportMailData struct {
	Name   string
	OptIn  bool
	Course model.Course
	Users  []*model.User
}

func (a *API) notifyCourseImported(ctx context.Context, d courseImportMailData, mailAddr string, subject string) error {
	tmpl, err := template.ParseFS(courseImportTemplateFS, "template/*.gotemplate")
	if err != nil {
		return err
	}
	var body bytes.Buffer
	if err := tmpl.ExecuteTemplate(&body, "mail-course-registered.gotemplate", d); err != nil {
		return err
	}
	return a.dao.EmailDao.Create(ctx, &model.Email{
		From:    tools.Cfg.Mail.Sender,
		To:      mailAddr,
		Subject: subject,
		Body:    body.String(),
	})
}
