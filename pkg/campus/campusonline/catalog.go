package campusonline

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/TUM-Dev/gocast/pkg/campus"
	"github.com/TUM-Dev/gocast/pkg/campus/campusonline/internal/gen/course"
)

func (c *Client) Course(ctx context.Context, id string) (campus.Course, error) {
	resp, err := c.course.CourseRestServiceGetCourseWithResponse(ctx, id)
	if err != nil {
		return campus.Course{}, fmt.Errorf("get course %s: %w", id, err)
	}
	if err := check("get course "+id, resp.HTTPResponse, resp.Body, resp.JSON200 != nil); err != nil {
		return campus.Course{}, err
	}
	return toCourse(*resp.JSON200), nil
}

func (c *Client) Courses(ctx context.Context, q campus.CourseQuery) ([]campus.Course, error) {
	var found []course.CourseResource
	if len(q.IDs) > 0 {
		for _, batch := range batches(q.IDs) {
			page, err := c.findCourses(ctx, course.CourseRestServiceFindCoursesParams{CourseUids: &batch})
			if err != nil {
				return nil, err
			}
			found = append(found, page...)
		}
	} else {
		var err error
		found, err = c.findCourses(ctx, course.CourseRestServiceFindCoursesParams{
			SemesterKey: ptr(semesterKey(q.Semester)),
		})
		if err != nil {
			return nil, err
		}
	}

	courses := make([]campus.Course, 0, len(found))
	for _, r := range found {
		courses = append(courses, toCourse(r))
	}
	return courses, nil
}

func (c *Client) findCourses(ctx context.Context, params course.CourseRestServiceFindCoursesParams) ([]course.CourseResource, error) {
	params.Limit = ptr(int32(pageLimit))
	return collect(func(cursor *string) (*[]course.CourseResource, *string, error) {
		params.Cursor = cursor
		resp, err := c.course.CourseRestServiceFindCoursesWithResponse(ctx, &params)
		if err != nil {
			return nil, nil, fmt.Errorf("find courses: %w", err)
		}
		if err := check("find courses", resp.HTTPResponse, resp.Body, resp.JSON200 != nil); err != nil {
			return nil, nil, err
		}
		return resp.JSON200.Items, resp.JSON200.NextCursor, nil
	})
}

func toCourse(r course.CourseResource) campus.Course {
	var language string
	if r.MainLanguageOfInstruction != nil {
		switch l := strings.ToLower(string(*r.MainLanguageOfInstruction)); l {
		case "de", "en":
			language = l
		}
	}
	return campus.Course{
		ID:       r.Uid,
		Title:    i18n(r.Title.Value),
		Semester: parseSemesterKey(r.SemesterKey),
		OrgID:    r.OrganisationUid,
		Language: language,
	}
}

// semesterKey renders a semester the way the API keys it, such as "2026W".
func semesterKey(s campus.Semester) string {
	return strconv.Itoa(s.Year) + s.Term
}

func parseSemesterKey(key string) campus.Semester {
	if len(key) < 2 {
		return campus.Semester{}
	}
	year, err := strconv.Atoi(key[:len(key)-1])
	if err != nil {
		return campus.Semester{}
	}
	return campus.Semester{Year: year, Term: key[len(key)-1:]}
}
