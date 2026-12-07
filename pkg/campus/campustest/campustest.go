// Package campustest is an in-memory campus system for tests.
package campustest

import (
	"context"
	"fmt"
	"time"

	"github.com/TUM-Dev/gocast/pkg/campus"
)

// Fake implements every pkg/campus interface from its fields. Err, when set, fails
// every call.
type Fake struct {
	CourseList     []campus.Course
	Events         []campus.Event
	RoomList       []campus.Room
	People         map[string][]campus.Person  // by course ID
	CourseContacts map[string][]campus.Contact // by course ID
	// Parents maps an organisation to its parent.
	Parents map[string]string
	Err     error
}

func (f *Fake) Course(_ context.Context, id string) (campus.Course, error) {
	if f.Err != nil {
		return campus.Course{}, f.Err
	}
	for _, c := range f.CourseList {
		if c.ID == id {
			return c, nil
		}
	}
	return campus.Course{}, fmt.Errorf("no course %s", id)
}

func (f *Fake) Courses(_ context.Context, q campus.CourseQuery) ([]campus.Course, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	var out []campus.Course
	for _, c := range f.CourseList {
		if len(q.IDs) > 0 {
			for _, id := range q.IDs {
				if c.ID == id {
					out = append(out, c)
				}
			}
		} else if c.Semester == q.Semester {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *Fake) CourseEvents(_ context.Context, courseID string) ([]campus.Event, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	var out []campus.Event
	for _, e := range f.Events {
		if e.CourseID == courseID {
			out = append(out, e)
		}
	}
	return out, nil
}

func (f *Fake) RoomEvents(_ context.Context, roomIDs []string, from, to time.Time) ([]campus.Event, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	day := func(t time.Time) string { return t.Format(time.DateOnly) }
	var out []campus.Event
	for _, e := range f.Events {
		in := e.Start.Location()
		if d := day(e.Start); d < day(from.In(in)) || d > day(to.In(in)) {
			continue
		}
		for _, r := range roomIDs {
			if e.RoomID == r {
				out = append(out, e)
			}
		}
	}
	return out, nil
}

func (f *Fake) Rooms(_ context.Context, ids []string) ([]campus.Room, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	var out []campus.Room
	for _, r := range f.RoomList {
		for _, id := range ids {
			if r.ID == id {
				out = append(out, r)
				break
			}
		}
	}
	return out, nil
}

func (f *Fake) Participants(_ context.Context, courseID string) ([]campus.Person, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	return f.People[courseID], nil
}

func (f *Fake) Contacts(_ context.Context, courseID string) ([]campus.Contact, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	// A copy, so callers that adjust contacts don't change the fake.
	return append([]campus.Contact(nil), f.CourseContacts[courseID]...), nil
}

func (f *Fake) Subtree(_ context.Context, rootIDs []string) (map[string]bool, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	in := map[string]bool{}
	for _, r := range rootIDs {
		in[r] = true
	}
	// Repeat until nothing is added, which handles any depth.
	for changed := true; changed; {
		changed = false
		for child, parent := range f.Parents {
			if in[parent] && !in[child] {
				in[child] = true
				changed = true
			}
		}
	}
	return in, nil
}
