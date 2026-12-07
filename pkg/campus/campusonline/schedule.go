package campusonline

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/TUM-Dev/gocast/pkg/campus"
	"github.com/TUM-Dev/gocast/pkg/campus/campusonline/internal/gen/appointment"
	"github.com/TUM-Dev/gocast/pkg/campus/campusonline/internal/gen/facilities"
)

const dateLayout = "2006-01-02"

func (c *Client) CourseEvents(ctx context.Context, courseID string) ([]campus.Event, error) {
	found, err := c.findAppointments(ctx, appointment.AppointmentRestServiceFindAppointmentsParams{CourseUid: &courseID})
	if err != nil {
		return nil, err
	}
	return c.toEvents(found), nil
}

func (c *Client) RoomEvents(ctx context.Context, roomIDs []string, from, to time.Time) ([]campus.Event, error) {
	var events []campus.Event
	// The filter takes a single room, so each is its own query.
	for _, room := range roomIDs {
		found, err := c.findAppointments(ctx, appointment.AppointmentRestServiceFindAppointmentsParams{
			RoomUid: &room,
			StartAt: ptr(from.In(c.loc).Format(dateLayout)),
			EndAt:   ptr(to.In(c.loc).Format(dateLayout)),
		})
		if err != nil {
			return nil, err
		}
		// The filter works on whole days; trim to the exact range.
		for _, e := range c.toEvents(found) {
			if e.End.After(from) && !e.Start.After(to) {
				events = append(events, e)
			}
		}
	}
	return events, nil
}

func (c *Client) findAppointments(ctx context.Context, params appointment.AppointmentRestServiceFindAppointmentsParams) ([]appointment.AppointmentResource, error) {
	params.Limit = ptr(int32(pageLimit))
	return collect(func(cursor *string) (*[]appointment.AppointmentResource, *string, error) {
		params.Cursor = cursor
		resp, err := c.appointment.AppointmentRestServiceFindAppointmentsWithResponse(ctx, &params)
		if err != nil {
			return nil, nil, fmt.Errorf("find appointments: %w", err)
		}
		if err := check("find appointments", resp.HTTPResponse, resp.Body); err != nil {
			return nil, nil, err
		}
		return resp.JSON200.Items, resp.JSON200.NextCursor, nil
	})
}

func (c *Client) toEvents(found []appointment.AppointmentResource) []campus.Event {
	events := make([]campus.Event, 0, len(found))
	for _, a := range found {
		events = append(events, campus.Event{
			ID:          a.Uid,
			CourseID:    deref(a.CourseUid),
			RoomID:      deref(a.RoomUid),
			Start:       a.StartAt.In(c.loc),
			End:         a.EndAt.In(c.loc),
			Status:      eventStatus(a.StatusTypeKey),
			Comment:     deref(a.Comment),
			SuccessorID: deref(a.SuccessorUid),
		})
	}
	return events
}

func eventStatus(key string) campus.EventStatus {
	switch key {
	case "CONFIRMED":
		return campus.EventConfirmed
	case "PLANNED":
		return campus.EventPlanned
	case "CANCELLED", "DELETED", "REJECTED":
		return campus.EventCancelled
	case "RESCHEDULED":
		return campus.EventRescheduled
	default:
		return campus.EventOther
	}
}

func (c *Client) Rooms(ctx context.Context, ids []string) ([]campus.Room, error) {
	// The API drops a room_uid that is not a number, and with none left it pages
	// through every room on campus.
	var numeric []string
	for _, id := range ids {
		if _, err := strconv.Atoi(id); err == nil {
			numeric = append(numeric, id)
		}
	}
	var rooms []campus.Room
	for _, batch := range batches(numeric) {
		params := facilities.GetRoomsParams{RoomUid: &batch, Limit: ptr(int32(pageLimit))}
		found, err := collect(func(cursor *string) (*[]facilities.RoomsResource, *string, error) {
			params.Cursor = cursor
			resp, err := c.facilities.GetRoomsWithResponse(ctx, &params)
			if err != nil {
				return nil, nil, fmt.Errorf("get rooms: %w", err)
			}
			if err := check("get rooms", resp.HTTPResponse, resp.Body); err != nil {
				return nil, nil, err
			}
			return resp.JSON200.Items, resp.JSON200.NextCursor, nil
		})
		if err != nil {
			return nil, err
		}
		for _, r := range found {
			if r.RoomUid == nil {
				continue
			}
			rooms = append(rooms, campus.Room{
				ID:   strconv.Itoa(*r.RoomUid),
				Code: deref(r.Key),
				Name: strings.TrimSpace(deref(r.RoomAdditionalInfo)),
			})
		}
	}
	return rooms, nil
}
