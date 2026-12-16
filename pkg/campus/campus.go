// Package campus is what GoCast needs of a campus management system: its courses,
// their lectures and rooms, who is enrolled and who teaches. Each capability is its own
// interface so a system that lacks one, such as enrolments, can still provide the rest.
// pkg/campus/campusonline implements all of them for CAMPUSonline.
//
// IDs are the system's own, kept as opaque strings.
package campus

import (
	"context"
	"time"
)

// Semester is a teaching term: Term is "W" for winter or "S" for summer, and a winter
// term carries the year it starts in.
type Semester struct {
	Year int
	Term string
}

type Course struct {
	ID       string
	Title    string
	Semester Semester
	OrgID    string
	// Language is "de", "en" or empty when the system does not say.
	Language string
}

// CourseQuery selects courses either by IDs or by semester. With IDs set, the other
// fields are ignored.
type CourseQuery struct {
	IDs      []string
	Semester Semester
}

type EventStatus int

const (
	EventConfirmed EventStatus = iota
	EventPlanned
	EventCancelled
	// EventRescheduled has moved to the event in SuccessorID.
	EventRescheduled
	// EventOther covers states GoCast does not act on, such as all-day blocks.
	EventOther
)

// Event is one lecture or other booking of a course or room.
type Event struct {
	ID string
	// CourseID is empty for bookings that belong to no course.
	CourseID    string
	RoomID      string
	Start, End  time.Time
	Status      EventStatus
	Comment     string
	SuccessorID string
}

type Room struct {
	ID   string
	Code string
	Name string
}

type Person struct {
	ID                  string
	MatriculationNumber string
	Username            string
	Email               string
	GivenName           string
	Surname             string
}

type Contact struct {
	Person
	Role string
	// Main marks the people responsible for the course, who get told about its import.
	Main bool
	// Lecturer marks those who teach the course rather than assist with it. Every Main
	// contact is one.
	Lecturer bool
}

type Catalog interface {
	Course(ctx context.Context, id string) (Course, error)
	Courses(ctx context.Context, q CourseQuery) ([]Course, error)
}

type Schedule interface {
	CourseEvents(ctx context.Context, courseID string) ([]Event, error)
	// RoomEvents returns every booking of the rooms on the days from through to, both
	// whole days in the university's time zone: the import form picks dates.
	RoomEvents(ctx context.Context, roomIDs []string, from, to time.Time) ([]Event, error)
	Rooms(ctx context.Context, ids []string) ([]Room, error)
}

type Enrollments interface {
	// Participants returns the people whose enrolment is confirmed.
	Participants(ctx context.Context, courseID string) ([]Person, error)
}

type Staff interface {
	Contacts(ctx context.Context, courseID string) ([]Contact, error)
}

type Orgs interface {
	// Subtree returns the given organisations and everything below them.
	Subtree(ctx context.Context, rootIDs []string) (map[string]bool, error)
}
