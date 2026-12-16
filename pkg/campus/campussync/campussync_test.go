package campussync

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gorm.io/gorm"

	"github.com/TUM-Dev/gocast/dao"
	"github.com/TUM-Dev/gocast/mock_dao"
	"github.com/TUM-Dev/gocast/model"
	"github.com/TUM-Dev/gocast/pkg/campus"
	"github.com/TUM-Dev/gocast/pkg/campus/campustest"
)

func service(fake *campustest.Fake, d dao.DaoWrapper) Service {
	return Service{
		Dao: d, Catalog: fake, Schedule: fake, Enrollments: fake, Staff: fake, Orgs: fake,
		Log: slog.Default(),
	}
}

func TestSyncEnrollmentsAddsThoseWithAMatriculationNumber(t *testing.T) {
	ctrl := gomock.NewController(t)
	users := mock_dao.NewMockUsersDao(ctrl)
	fake := &campustest.Fake{People: map[string][]campus.Person{
		"950942367": {{ID: "AA", MatriculationNumber: "01234567"}, {ID: "BB"}},
	}}
	users.EXPECT().AddUsersToCourseByTUMIDs([]string{"01234567"}, uint(7)).Return(nil)

	service(fake, dao.DaoWrapper{UsersDao: users}).SyncEnrollments(context.Background(), []model.Course{
		{Model: gorm.Model{ID: 7}, TUMOnlineIdentifier: "950942367"},
	})
}

func TestSyncEnrollmentsKeepsGoingAfterAFailedCourse(t *testing.T) {
	ctrl := gomock.NewController(t)
	users := mock_dao.NewMockUsersDao(ctrl)
	fake := &campustest.Fake{Err: errors.New("TUMonline is down")}
	// No call expected: nothing to add when the campus fails.

	service(fake, dao.DaoWrapper{UsersDao: users}).SyncEnrollments(context.Background(), []model.Course{
		{Model: gorm.Model{ID: 7}, TUMOnlineIdentifier: "1"},
		{Model: gorm.Model{ID: 8}, TUMOnlineIdentifier: "2"},
	})
}

func TestSyncEventsCreatesMissingStreamsAndDeletesCancelledOnes(t *testing.T) {
	ctrl := gomock.NewController(t)
	streams := mock_dao.NewMockStreamsDao(ctrl)
	courses := mock_dao.NewMockCoursesDao(ctrl)
	start := time.Date(2026, 10, 19, 10, 0, 0, 0, time.UTC)
	fake := &campustest.Fake{
		Events: []campus.Event{
			{ID: "100", CourseID: "9", RoomID: "67761", Start: start, End: start.Add(2 * time.Hour), Status: campus.EventConfirmed},
			{ID: "101", CourseID: "9", RoomID: "67761", Start: start.AddDate(0, 0, 7), Status: campus.EventPlanned},
			{ID: "106", CourseID: "9", RoomID: "1", Start: start.AddDate(0, 0, 1), Status: campus.EventConfirmed},
			{ID: "102", CourseID: "9", Status: campus.EventCancelled},
			{ID: "103", CourseID: "9", Status: campus.EventRescheduled, SuccessorID: "104"},
			{ID: "105", CourseID: "9", Status: campus.EventOther},
		},
		RoomList: []campus.Room{{ID: "67761", Code: "8120.01.101", Name: "Audimax im Galileo"}},
	}
	streams.EXPECT().DeleteStreamsWithTumID([]uint{102, 103})
	streams.EXPECT().GetStreamByTumOnlineID(gomock.Any(), uint(100)).Return(model.Stream{}, gorm.ErrRecordNotFound)
	streams.EXPECT().GetStreamByTumOnlineID(gomock.Any(), uint(101)).Return(model.Stream{Model: gorm.Model{ID: 1}}, nil)
	streams.EXPECT().GetStreamByTumOnlineID(gomock.Any(), uint(106)).Return(model.Stream{}, gorm.ErrRecordNotFound)
	halls := mock_dao.NewMockLectureHallsDao(ctrl)
	halls.EXPECT().GetAllLectureHalls().Return([]model.LectureHall{
		{Model: gorm.Model{ID: 3}, Name: "Galileo Audimax", CampusRoomID: "67761"},
		{Model: gorm.Model{ID: 4}, Name: "mobil"},
	})
	var saved model.Course
	courses.EXPECT().UpdateCourse(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, c model.Course) error {
		saved = c
		return nil
	})

	err := service(fake, dao.DaoWrapper{StreamsDao: streams, CoursesDao: courses, LectureHallsDao: halls}).
		SyncEvents(context.Background(), model.Course{Model: gorm.Model{ID: 7}, TUMOnlineIdentifier: "9"}, true)
	require.NoError(t, err)

	require.Len(t, saved.Streams, 2, "only the lectures without a stream get one")
	s := saved.Streams[0]
	assert.Equal(t, uint(100), s.TUMOnlineEventID)
	assert.Equal(t, uint(7), s.CourseID)
	assert.True(t, s.Start.Equal(start))
	assert.Equal(t, "Audimax im Galileo", s.RoomName)
	assert.Equal(t, "8120.01.101", s.RoomCode)
	assert.Equal(t, uint(3), s.LectureHallID, "the hall with the event's campus room")
	assert.NotEmpty(t, s.StreamKey)
	assert.Equal(t, uint(106), saved.Streams[1].TUMOnlineEventID)
	assert.Zero(t, saved.Streams[1].LectureHallID, "no hall has the room")
}

func TestSyncEventsLeavesHallsUnassignedUnlessAsked(t *testing.T) {
	ctrl := gomock.NewController(t)
	streams := mock_dao.NewMockStreamsDao(ctrl)
	courses := mock_dao.NewMockCoursesDao(ctrl)
	halls := mock_dao.NewMockLectureHallsDao(ctrl)
	halls.EXPECT().GetAllLectureHalls().Times(0)
	fake := &campustest.Fake{Events: []campus.Event{{ID: "100", CourseID: "9", RoomID: "67761", Status: campus.EventConfirmed}}}
	streams.EXPECT().DeleteStreamsWithTumID(gomock.Any())
	streams.EXPECT().GetStreamByTumOnlineID(gomock.Any(), uint(100)).Return(model.Stream{}, gorm.ErrRecordNotFound)
	var saved model.Course
	courses.EXPECT().UpdateCourse(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, c model.Course) error {
		saved = c
		return nil
	})

	err := service(fake, dao.DaoWrapper{StreamsDao: streams, CoursesDao: courses, LectureHallsDao: halls}).
		SyncEvents(context.Background(), model.Course{Model: gorm.Model{ID: 7}, TUMOnlineIdentifier: "9"}, false)
	require.NoError(t, err)
	require.Len(t, saved.Streams, 1)
	assert.Zero(t, saved.Streams[0].LectureHallID)
}

func TestMayAssignHalls(t *testing.T) {
	course := model.Course{TUMOnlineIdentifier: "9"}
	fake := &campustest.Fake{CourseContacts: map[string][]campus.Contact{"9": {
		{Person: campus.Person{Username: "ge42abc"}, Main: true, Lecturer: true},
		{Person: campus.Person{Username: "ge77lec"}, Lecturer: true},
		{Person: campus.Person{Username: "ge99xyz"}, Role: "Tutor"},
	}}}
	s := service(fake, dao.DaoWrapper{})

	assert.True(t, s.mayAssignHalls(context.Background(), course, model.User{Role: model.AdminType}), "an administrator")
	assert.True(t, s.mayAssignHalls(context.Background(), course, model.User{Role: model.LecturerType, LrzID: "GE42ABC"}), "the main lecturer")
	assert.True(t, s.mayAssignHalls(context.Background(), course, model.User{Role: model.LecturerType, LrzID: "ge77lec"}), "another lecturer")
	assert.False(t, s.mayAssignHalls(context.Background(), course, model.User{Role: model.LecturerType, LrzID: "ge99xyz"}), "a tutor")
	assert.False(t, s.mayAssignHalls(context.Background(), course, model.User{Role: model.LecturerType}), "a lecturer without an LRZ ID")

	fake.Err = errors.New("down")
	assert.False(t, s.mayAssignHalls(context.Background(), course, model.User{Role: model.LecturerType, LrzID: "ge42abc"}), "contacts that fail to load")
}

func TestImportCandidates(t *testing.T) {
	start := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	from, to := start.Add(-time.Hour), start.AddDate(0, 0, 7)
	halls := []model.LectureHall{
		{Model: gorm.Model{ID: 1}, Name: "FMI_HS1", FullName: "MI HS1", CampusRoomID: "12325"},
		{Model: gorm.Model{ID: 2}, Name: "mobil", FullName: "Mobil"},
	}
	fake := func() *campustest.Fake {
		return &campustest.Fake{
			CourseList: []campus.Course{
				{ID: "1", Title: "Machine Learning", OrgID: "48037", Language: "en"},
				{ID: "2", Title: "Analysis", OrgID: "53597"},
				{ID: "3", Title: "Databases", OrgID: "53598"},
			},
			Events: []campus.Event{
				{ID: "10", CourseID: "1", RoomID: "12325", Start: start.Add(24 * time.Hour), End: start.Add(26 * time.Hour)},
				{ID: "11", CourseID: "1", RoomID: "12325", Start: start, End: start.Add(2 * time.Hour), Status: campus.EventPlanned},
				{ID: "12", CourseID: "1", RoomID: "12325", Start: start, End: start.Add(time.Hour), Status: campus.EventCancelled},
				{ID: "20", CourseID: "2", RoomID: "12325", Start: start, End: start.Add(time.Hour)},
				{ID: "30", CourseID: "3", RoomID: "12325", Start: start, End: start.Add(time.Hour), Comment: "Videoübertragung aus"},
				{ID: "40", RoomID: "12325", Start: start, End: start.Add(time.Hour)},
			},
			CourseContacts: map[string][]campus.Contact{
				"1": {{Person: campus.Person{Email: "a@tum.de"}}, {Person: campus.Person{Email: "b@tum.de"}}},
			},
			Parents: map[string]string{"48037": "53598", "53598": "51897", "53597": "51897"},
		}
	}

	t.Run("finds the department's courses in the halls", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		hallsDao := mock_dao.NewMockLectureHallsDao(ctrl)
		hallsDao.EXPECT().GetAllLectureHalls().Return(halls)

		got, err := service(fake(), dao.DaoWrapper{LectureHallsDao: hallsDao}).
			ImportCandidates(context.Background(), from, to, "53598")
		require.NoError(t, err)

		// Analysis is another department's, Databases asked not to be recorded, and the
		// booking without a course is no lecture.
		require.Len(t, got, 1)
		c := got[0]
		assert.Equal(t, "Machine Learning", c.Title)
		require.Len(t, c.Events, 2, "the cancelled lecture is left out")
		assert.Equal(t, "11", c.Events[0].ID, "events are in time order")
		assert.Equal(t, "MI HS1", c.Events[0].Hall.FullName)
		require.Len(t, c.Contacts, 2)
		assert.True(t, c.Contacts[0].Main && c.Contacts[1].Main, "with no main lecturer, everyone is told")
	})

	t.Run("offers a course without contacts when they fail to load", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		hallsDao := mock_dao.NewMockLectureHallsDao(ctrl)
		hallsDao.EXPECT().GetAllLectureHalls().Return(halls)
		s := service(fake(), dao.DaoWrapper{LectureHallsDao: hallsDao})
		s.Staff = failingStaff{}

		got, err := s.ImportCandidates(context.Background(), from, to, "53598")
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Empty(t, got[0].Contacts)
	})

	t.Run("needs a hall with a room", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		hallsDao := mock_dao.NewMockLectureHallsDao(ctrl)
		hallsDao.EXPECT().GetAllLectureHalls().Return(halls[1:])

		_, err := service(fake(), dao.DaoWrapper{LectureHallsDao: hallsDao}).
			ImportCandidates(context.Background(), from, to, "53598")
		assert.Error(t, err)
	})

	t.Run("is off without the capabilities", func(t *testing.T) {
		_, err := Service{Log: slog.Default()}.ImportCandidates(context.Background(), from, to, "53598")
		assert.ErrorIs(t, err, ErrNoImport)
	})
}

type failingStaff struct{}

func (failingStaff) Contacts(context.Context, string) ([]campus.Contact, error) {
	return nil, errors.New("account API is down")
}
