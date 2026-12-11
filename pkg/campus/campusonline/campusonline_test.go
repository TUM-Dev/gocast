package campusonline

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/TUM-Dev/gocast/pkg/campus"
)

// fakeAPI serves canned CAMPUSonline responses by method and path, and records the
// query of each request.
type fakeAPI struct {
	t      *testing.T
	routes map[string]func(w http.ResponseWriter, r *http.Request)
	// The client sends some requests concurrently.
	mu      sync.Mutex
	queries map[string][]string
}

// sent returns the query strings of the requests to key, in the order they arrived.
func (f *fakeAPI) sent(key string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.queries[key]...)
}

func newClient(t *testing.T, routes map[string]func(w http.ResponseWriter, r *http.Request)) (*Client, *fakeAPI) {
	t.Helper()
	api := &fakeAPI{t: t, routes: routes, queries: map[string][]string{}}
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	berlin, err := time.LoadLocation("Europe/Berlin")
	require.NoError(t, err)
	c, err := New(Config{BaseURL: srv.URL, ClientID: "id", ClientSecret: "secret", Location: berlin})
	require.NoError(t, err)
	return c, api
}

func (f *fakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/co-tm-core/swagger/token" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"token","token_type":"Bearer","expires_in":300}`)
		return
	}
	if r.Header.Get("Authorization") != "Bearer token" {
		f.t.Errorf("%s %s without the token", r.Method, r.URL.Path)
	}
	key := r.Method + " " + r.URL.Path
	f.mu.Lock()
	f.queries[key] = append(f.queries[key], r.URL.RawQuery)
	f.mu.Unlock()
	handler, ok := f.routes[key]
	if !ok {
		f.t.Errorf("unexpected request %s", key)
		http.NotFound(w, r)
		return
	}
	handler(w, r)
}

func reply(body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}
}

const courseJSON = `{"uid":"950942367","courseClassificationKey":"LVEAB","courseTypeKey":"VI",
	"mainLanguageOfInstruction":"EN","organisationUid":"48037","semesterHours":6.0,"semesterKey":"2026W",
	"title":{"value":{"de":"Maschinelles Lernen (IN2064)","en":"Machine Learning (IN2064)"}}}`

func TestCourseMapsTitleSemesterAndLanguage(t *testing.T) {
	c, _ := newClient(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /co-tm-core/course/api/courses/950942367": reply(courseJSON),
	})

	got, err := c.Course(context.Background(), "950942367")
	require.NoError(t, err)
	assert.Equal(t, campus.Course{
		ID:       "950942367",
		Title:    "Maschinelles Lernen (IN2064)",
		Semester: campus.Semester{Year: 2026, Term: "W"},
		OrgID:    "48037",
		Language: "en",
	}, got)
}

func TestCoursesFollowsTheCursor(t *testing.T) {
	c, api := newClient(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /co-tm-core/course/api/courses": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("cursor") == "" {
				reply(`{"items":[`+courseJSON+`],"nextCursor":"page2"}`)(w, r)
				return
			}
			reply(`{"items":[`+strings.Replace(courseJSON, "950942367", "950944516", 1)+`]}`)(w, r)
		},
	})

	got, err := c.Courses(context.Background(), campus.CourseQuery{Semester: campus.Semester{Year: 2026, Term: "W"}})
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "950944516", got[1].ID)
	assert.Contains(t, api.sent("GET /co-tm-core/course/api/courses")[0], "semester_key=2026W")
}

func TestCourseEventsAreInTheUniversityTimeZone(t *testing.T) {
	c, _ := newClient(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /co-res-core/appointment/api/appointments": reply(`{"items":[
			{"uid":"892907630","courseUid":"950942367","roomUid":"67761","startAt":"2026-10-19T10:00:00",
			 "endAt":"2026-10-19T12:00:00","statusTypeKey":"CONFIRMED","eventTypeKey":"REGULAR"},
			{"uid":"892907629","courseUid":"950942367","startAt":"2026-10-12T10:00:00",
			 "endAt":"2026-10-12T12:00:00","statusTypeKey":"DELETED","eventTypeKey":"REGULAR"},
			{"uid":"892907640","courseUid":"950942367","startAt":"2026-11-12T10:00:00","successorUid":"892907641",
			 "endAt":"2026-11-12T12:00:00","statusTypeKey":"RESCHEDULED","eventTypeKey":"REGULAR"}]}`),
	})

	got, err := c.CourseEvents(context.Background(), "950942367")
	require.NoError(t, err)
	require.Len(t, got, 3)
	assert.True(t, got[0].Start.Equal(time.Date(2026, 10, 19, 8, 0, 0, 0, time.UTC)), "start = %v", got[0].Start)
	assert.Equal(t, campus.EventConfirmed, got[0].Status)
	assert.Equal(t, "67761", got[0].RoomID)
	assert.Equal(t, campus.EventCancelled, got[1].Status)
	assert.Equal(t, campus.EventRescheduled, got[2].Status)
	assert.Equal(t, "892907641", got[2].SuccessorID)
}

func TestRoomEventsCoversWholeDays(t *testing.T) {
	c, api := newClient(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /co-res-core/appointment/api/appointments": reply(`{"items":[
			{"uid":"1","courseUid":"9","roomUid":"67761","startAt":"2026-11-02T08:00:00","endAt":"2026-11-02T10:00:00","statusTypeKey":"CONFIRMED","eventTypeKey":"REGULAR"},
			{"uid":"2","courseUid":"9","roomUid":"67761","startAt":"2026-11-02T14:00:00","endAt":"2026-11-02T16:00:00","statusTypeKey":"CONFIRMED","eventTypeKey":"REGULAR"}]}`),
	})
	// What the import form sends for the dates 2026-10-26 to 2026-11-02: UTC midnight.
	from := time.Date(2026, 10, 26, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)

	got, err := c.RoomEvents(context.Background(), []string{"67761"}, from, to)
	require.NoError(t, err)
	// The last day's lectures are later than midnight but still in range.
	require.Len(t, got, 2)
	q := api.sent("GET /co-res-core/appointment/api/appointments")[0]
	assert.Contains(t, q, "start_at=2026-10-26")
	assert.Contains(t, q, "end_at=2026-11-02")
}

func TestParticipantsAsksForTheMatriculationNumber(t *testing.T) {
	c, api := newClient(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /co-tm-core/course/api/registrations": reply(`{"items":[
			{"uid":"1","courseUid":"950942367","courseGroupUid":"7","personUid":"AA","registrationStatus":"FIX","lastModifiedAt":"2026-09-22T00:04:00",
			 "personClaims":{"uid":"AA","givenName":"Ada","surname":"Lovelace","matriculationNumber":"01234567"}}]}`),
	})

	got, err := c.Participants(context.Background(), "950942367")
	require.NoError(t, err)
	assert.Equal(t, []campus.Person{{ID: "AA", MatriculationNumber: "01234567", GivenName: "Ada", Surname: "Lovelace"}}, got)
	// Without expand the API drops the claims silently.
	q := api.sent("GET /co-tm-core/course/api/registrations")[0]
	assert.Contains(t, q, "expand=personClaims")
	assert.Contains(t, q, "claim=CO_CLAIM_MATRICULATION_NUMBER")
}

func TestContactsMergesGroupsAndPrefersTheStaffAddress(t *testing.T) {
	c, _ := newClient(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /co-tm-core/course/api/lectureships": reply(`{"items":[
			{"uid":"1","courseUid":"9","functionKey":"LECTURER","personUid":"P1","personClaims":{"uid":"P1","givenName":"Ada","surname":"Lovelace"}},
			{"uid":"2","courseUid":"9","functionKey":"MAIN_LECTURER","personUid":"P1","personClaims":{"uid":"P1","givenName":"Ada","surname":"Lovelace"}},
			{"uid":"3","courseUid":"9","functionKey":"TUTOR","personUid":"P2","personClaims":{"uid":"P2","givenName":"Alan","surname":"Turing"}}]}`),
		"GET /co-tm-core/course/api/lectureship-functions": reply(`{"items":[
			{"key":"MAIN_LECTURER","name":{"value":{"de":"Leiter*in","en":"Main lecturer"}}},
			{"key":"TUTOR","name":{"value":{"de":"Tutor*in","en":"Tutor"}}}]}`),
		"POST /co-auth/account/api/users/search": reply(`{"items":[
			{"personUid":"P1","accounts":[
				{"accountTypeKey":"STUDENT","username":"ab12cde","email":"ada@mytum.de"},
				{"accountTypeKey":"STAFF","username":"ab12cde","email":"ada@tum.de"}]},
			{"personUid":"P2","accounts":[{"accountTypeKey":"STUDENT","username":"cd34efg","email":"alan@mytum.de"}]}]}`),
	})

	got, err := c.Contacts(context.Background(), "9")
	require.NoError(t, err)
	assert.Equal(t, []campus.Contact{
		{Person: campus.Person{ID: "P1", Username: "ab12cde", Email: "ada@tum.de", GivenName: "Ada", Surname: "Lovelace"}, Role: "Main lecturer", Main: true, Lecturer: true},
		{Person: campus.Person{ID: "P2", Username: "cd34efg", Email: "alan@mytum.de", GivenName: "Alan", Surname: "Turing"}, Role: "Tutor"},
	}, got)
}

func TestSubtreeWalksDownFromTheRoots(t *testing.T) {
	c, api := newClient(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /co-brm-core/org/api/organisations": reply(`{"items":[
			{"uid":"1"},{"uid":"53598","parentUid":"1"},{"uid":"48037","parentUid":"53598"},
			{"uid":"99","parentUid":"48037"},{"uid":"53597","parentUid":"1"}]}`),
	})

	got, err := c.Subtree(context.Background(), []string{"53598"})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"53598": true, "48037": true, "99": true}, got)

	got, err = c.Subtree(context.Background(), []string{"53597"})
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"53597": true}, got)
	assert.Len(t, api.sent("GET /co-brm-core/org/api/organisations"), 1, "the tree is loaded once")
}

func TestAnUnreleasedEndpointSaysSo(t *testing.T) {
	c, _ := newClient(t, map[string]func(http.ResponseWriter, *http.Request){
		"GET /co-brm-core/facilities/api/rooms": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, "<title>Nicht freigegeben | Not available</title>")
		},
	})

	_, err := c.Rooms(context.Background(), []string{"67761"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not released")
}

func TestRoomsSkipsIDsTheAPIWouldIgnore(t *testing.T) {
	// No route: a request would fail the test.
	c, _ := newClient(t, map[string]func(http.ResponseWriter, *http.Request){})

	got, err := c.Rooms(context.Background(), []string{"", "MI HS1"})
	require.NoError(t, err)
	assert.Empty(t, got)
}
