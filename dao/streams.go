package dao

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
	"uuid"

	"gorm.io/gorm/clause"

	"gorm.io/gorm"

	"github.com/TUM-Dev/gocast/model"
)

//go:generate go tool mockgen -source=streams.go -destination ../mock_dao/streams.go

type StreamsDao interface {
	CreateStream(stream *model.Stream) error
	CreateStreams(streams []model.Stream) error
	AddVodView(id string) error

	GetDueStreamsForRunners() ([]model.Stream, error)
	GetStreamByKey(ctx context.Context, key string) (stream model.Stream, err error)
	GetStreamByTumOnlineID(ctx context.Context, id uint) (stream model.Stream, err error)
	GetStreamByID(ctx context.Context, id string) (stream model.Stream, err error)
	GetAllStreams() ([]model.Stream, error)
	GetRecordedStreamsForExport(ctx context.Context, courseID uint) ([]model.Stream, error)
	ExecAllStreamsWithCoursesAndSubtitlesBatched(f func([]StreamWithCourseAndSubtitles))
	GetCurrentLive(ctx context.Context) (currentLive []model.Stream, err error)
	GetLiveStreamsInLectureHall(lectureHallId uint) ([]model.Stream, error)
	GetSoonStartingStreamInfo(user *model.User, slug string, year int, term string) (string, string, error)
	CreateOrGetTestCourse(user *model.User) (model.Course, error)

	SetLectureHall(streamIDs []uint, lectureHallID uint) error
	UnsetLectureHall(streamIDs []uint) error
	AssignLectureHall(streamIDs []uint, lectureHallID uint) error
	UpdateStream(stream model.Stream) error
	SaveRunnerJobForStream(streamID uint, version model.StreamVersion, runnerHostname, jobID string) error
	GetRunnerJobsForStream(streamID uint) ([]model.StreamRunnerJob, error)
	ClearRunnerJobsForStream(streamID uint) error
	ClearRunnerJobForStream(streamID uint, version model.StreamVersion) error
	HasRunnerJobForStreamVersion(streamID uint, version model.StreamVersion) (bool, error)
	CountRunnerJobsForStream(streamID uint) (int64, error)
	ClearRunnerJobsByHostname(hostname string) error
	GetStaleStreams(ctx context.Context) ([]model.Stream, error)
	UpdateSilences(silences []model.Silence, streamID string) error
	DeleteSilences(streamID string) error
	SetStreamNotLiveById(streamID uint) error
	SetStreamLiveNowTimestampById(streamID uint, liveNowTimestamp time.Time) error
	SaveEndedState(streamID uint, hasEnded bool) error
	SaveCOMBURL(stream *model.Stream, url string) error
	SaveCAMURL(stream *model.Stream, url string) error
	SavePRESURL(stream *model.Stream, url string) error
	SaveTranscodingProgress(progress model.TranscodingProgress) error
	// UpdateTranscodingProgress moves the percentage of a conversion that is under way.
	// It does nothing for a version with no row, or one that failed: a report that comes
	// late must not revive what a notification that came after it has ended.
	UpdateTranscodingProgress(streamVersion model.StreamVersion, streamId uint, progress int) error
	RemoveTranscodingProgress(streamVersion model.StreamVersion, streamId uint) error
	GetTranscodingProgressByVersion(streamVersion model.StreamVersion, streamId uint) (model.TranscodingProgress, error)
	SaveStream(vod *model.Stream) error
	ToggleVisibility(streamId uint, private bool) error
	// SetDuration stores the length of the stream's VOD in seconds. It writes that one
	// column, so it cannot undo what another update of the stream has just saved.
	SetDuration(streamID uint, seconds uint32) error
	// SetThumbInterval stores the seconds between two frames of the stream's sprites. It
	// writes that one column, like SetDuration.
	SetThumbInterval(streamID uint, seconds uint32) error
	// SetVOD points one version of the stream at its VOD and marks the stream a recording.
	// If it is the stream's first VOD and vodPrivate is set, the stream becomes private; it
	// never becomes public. It writes those columns only, and decides in the same
	// statement: the versions' VODs are reported concurrently, and acting on a copy read
	// before would put back what another one has just written. It returns
	// gorm.ErrRecordNotFound for a stream that is gone.
	SetVOD(streamID uint, version model.StreamVersion, url string, vodPrivate bool) error

	DeleteStream(streamID string)
	// RemoveStream is DeleteStream that reports a failure, for callers that audit the delete.
	RemoveStream(streamID string) error
	DeleteStreamsWithTumID(ids []uint)
	UpdateLectureSeries(model.Stream) error
	UpdateLectureSeriesTime(model.Stream) error
	DeleteLectureSeries(string) error

	// The course-scoped series operations v2 uses. A copied lecture keeps its series
	// identifier, so the identifier alone can name lectures in more than one course.
	UpdateCourseLectureSeries(courseID uint, seriesIdentifier string, update LectureSeriesUpdate) error
	UpdateCourseLectureSeriesTime(courseID, streamID uint, seriesIdentifier string, start, end time.Time) error
	DeleteCourseLectureSeries(courseID uint, seriesIdentifier string) error
	GetCourseLectureSeries(courseID uint, seriesIdentifier string) ([]model.Stream, error)
}

// LectureSeriesUpdate is what UpdateCourseLectureSeries sets; nil fields are left.
type LectureSeriesUpdate struct {
	Name        *string
	Description *string
	ChatEnabled *bool
	// 0 moves the series out of any hall. It also becomes the series' scheduled hall.
	LectureHallID *uint
	// SelfStreamed true moves the series out of its halls, false back into the halls
	// its lectures are scheduled in. Each lecture's scheduled hall stays as it is.
	SelfStreamed *bool
}

type streamsDao struct {
	db *gorm.DB
}

func (d streamsDao) GetDueStreamsForRunners() ([]model.Stream, error) {
	var res []model.Stream
	err := DB.Model(&model.Stream{}).
		Joins("JOIN courses c ON c.id = streams.course_id").
		Joins("JOIN lecture_halls lh on streams.lecture_hall_id = lh.id").
		Where("lecture_hall_id IS NOT NULL AND start BETWEEN NOW() AND DATE_ADD(NOW(), INTERVAL 10 MINUTE)" +
			"AND live_now = false AND recording = false AND (ended = false OR ended IS NULL) AND c.deleted_at IS null " +
			"AND NOT lh.legacy").
		Scan(&res).Error
	return res, err
}

func (d streamsDao) GetTranscodingProgressByVersion(v model.StreamVersion, streamId uint) (p model.TranscodingProgress, err error) {
	err = DB.Where("version = ? AND stream_id = ?", v, streamId).First(&p).Error
	return p, err
}

func NewStreamsDao() StreamsDao {
	return streamsDao{db: DB}
}

func (d streamsDao) CreateStream(stream *model.Stream) error {
	return DB.Create(stream).Error
}

// CreateStreams creates the streams, with their files, all or none: one insert, in
// gorm's transaction. The IDs are filled in.
func (d streamsDao) CreateStreams(streams []model.Stream) error {
	if len(streams) == 0 {
		return nil
	}
	return DB.Create(&streams).Error
}

func (d streamsDao) SaveTranscodingProgress(progress model.TranscodingProgress) error {
	return DB.Clauses(clause.OnConflict{UpdateAll: true}).Create(&progress).Error
}

func (d streamsDao) UpdateTranscodingProgress(v model.StreamVersion, streamId uint, progress int) error {
	// DB, like SaveTranscodingProgress: the two must reach the same rows.
	return DB.Model(&model.TranscodingProgress{}).
		Where("version = ? AND stream_id = ? AND failed = ?", v, streamId, false).
		Update("progress", progress).Error
}

// AddVodView counts a VoD view in the stream's stat row for the current hour.
func (d streamsDao) AddVodView(id string) error {
	intId, err := strconv.Atoi(id)
	if err != nil {
		return err
	}
	t := time.Now()
	hour := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, time.Local)
	// The increment happens in SQL: reading the row and saving viewers+1 lost every
	// view that ended while another was being counted.
	res := DB.Model(&model.Stat{}).
		Where("stream_id = ? AND live = ? AND time = ?", intId, false, hour).
		Update("viewers", gorm.Expr("viewers + 1"))
	if res.Error != nil || res.RowsAffected > 0 {
		return res.Error
	}
	// Two first views racing here leave two rows for the hour. That is fine: every
	// reader sums VoD rows.
	return DB.Create(&model.Stat{Time: hour, StreamID: uint(intId), Viewers: 1, Live: false}).Error
}

func (d streamsDao) GetStreamByKey(ctx context.Context, key string) (stream model.Stream, err error) {
	var res model.Stream
	err = DB.First(&res, "stream_key = ?", key).Error
	return res, err
}

func (d streamsDao) GetStreamByTumOnlineID(ctx context.Context, id uint) (stream model.Stream, err error) {
	var res model.Stream
	err = DB.Preload("Chats").First(&res, "tum_online_event_id = ?", id).Error
	if err != nil {
		return res, err
	}
	return res, nil
}

func (d streamsDao) GetStreamByID(ctx context.Context, id string) (stream model.Stream, err error) {
	if cached, found := Cache.Get(fmt.Sprintf("streambyid%v", id)); found {
		return cached.(model.Stream), nil
	}
	var res model.Stream
	err = DB.
		Preload("VideoSections", func(db *gorm.DB) *gorm.DB {
			return db.Order("start_hours, start_minutes, start_seconds asc")
		}).
		Preload("Files").
		Preload("Silences").
		First(&res, "id = ?", id).Error
	if err != nil {
		return res, err
	}
	Cache.SetWithTTL(fmt.Sprintf("streambyid%v", id), res, 1, time.Second*10)
	return res, nil
}

func (d streamsDao) UpdateLectureSeries(stream model.Stream) error {
	defer Cache.Clear()
	err := DB.Table("streams").Where(
		"`series_identifier` = ? AND `deleted_at` IS NULL",
		stream.SeriesIdentifier,
	).Updates(map[string]interface{}{
		"name":        stream.Name,
		"description": stream.Description,
	}).Error
	return err
}

// UpdateLectureSeriesTime applies the time-of-day and duration of stream to every other stream in
// its series, while keeping each of those streams on their own original date.
func (d streamsDao) UpdateLectureSeriesTime(stream model.Stream) error {
	defer Cache.Clear()

	if stream.SeriesIdentifier == "" {
		return nil
	}

	var streams []model.Stream
	if err := DB.Where("`series_identifier` = ? AND `deleted_at` IS NULL AND `id` != ?",
		stream.SeriesIdentifier, stream.ID).Find(&streams).Error; err != nil {
		return err
	}

	duration := stream.End.Sub(stream.Start)
	return DB.Transaction(func(tx *gorm.DB) error {
		for _, s := range streams {
			newStart := time.Date(s.Start.Year(), s.Start.Month(), s.Start.Day(),
				stream.Start.Hour(), stream.Start.Minute(), stream.Start.Second(), 0, s.Start.Location())
			newEnd := newStart.Add(duration)
			if err := tx.Model(&model.Stream{}).Where("id = ?", s.ID).Updates(map[string]interface{}{
				"start": newStart,
				"end":   newEnd,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (d streamsDao) DeleteLectureSeries(seriesIdentifier string) error {
	defer Cache.Clear()
	err := DB.Delete(&model.Stream{}, "`series_identifier` = ?", seriesIdentifier).Error
	return err
}

// courseSeries narrows a query to one course's lectures of a series.
func courseSeries(db *gorm.DB, courseID uint, seriesIdentifier string) *gorm.DB {
	return db.Model(&model.Stream{}).Where("course_id = ? AND series_identifier = ?", courseID, seriesIdentifier)
}

func (d streamsDao) UpdateCourseLectureSeries(courseID uint, seriesIdentifier string, update LectureSeriesUpdate) error {
	defer Cache.Clear()

	fields := map[string]interface{}{}
	if update.Name != nil {
		fields["name"] = *update.Name
	}
	if update.Description != nil {
		fields["description"] = *update.Description
	}
	if update.ChatEnabled != nil {
		fields["chat_enabled"] = *update.ChatEnabled
	}
	if update.LectureHallID != nil {
		// NULL rather than 0: lecture_hall_id is a foreign key.
		if *update.LectureHallID == 0 {
			fields["lecture_hall_id"] = nil
		} else {
			fields["lecture_hall_id"] = *update.LectureHallID
		}
		fields["scheduled_lecture_hall_id"] = fields["lecture_hall_id"]
	}
	if update.SelfStreamed != nil {
		if *update.SelfStreamed {
			fields["lecture_hall_id"] = nil
		} else {
			fields["lecture_hall_id"] = gorm.Expr("scheduled_lecture_hall_id")
		}
	}
	if len(fields) == 0 {
		return nil
	}

	return courseSeries(DB, courseID, seriesIdentifier).Updates(fields).Error
}

// UpdateCourseLectureSeriesTime sets one lecture's start and end, and gives every other
// lecture of the course in its series the same wall-clock time of day and duration on
// its own date. The time of day is read in each lecture's own location, so a series
// that crosses a daylight saving change stays at, say, 10:15 local.
func (d streamsDao) UpdateCourseLectureSeriesTime(courseID, streamID uint, seriesIdentifier string, start, end time.Time) error {
	defer Cache.Clear()

	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.Stream{}).Where("id = ? AND course_id = ?", streamID, courseID).
			Updates(map[string]interface{}{"start": start, "end": end}).Error; err != nil {
			return err
		}

		var others []model.Stream
		if err := courseSeries(tx, courseID, seriesIdentifier).Where("id != ?", streamID).
			Find(&others).Error; err != nil {
			return err
		}

		duration := end.Sub(start)
		for _, s := range others {
			ref := start.In(s.Start.Location())
			newStart := time.Date(s.Start.Year(), s.Start.Month(), s.Start.Day(),
				ref.Hour(), ref.Minute(), ref.Second(), 0, s.Start.Location())
			if err := tx.Model(&model.Stream{}).Where("id = ?", s.ID).Updates(map[string]interface{}{
				"start": newStart,
				"end":   newStart.Add(duration),
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (d streamsDao) DeleteCourseLectureSeries(courseID uint, seriesIdentifier string) error {
	defer Cache.Clear()
	return DB.Where("course_id = ? AND series_identifier = ?", courseID, seriesIdentifier).
		Delete(&model.Stream{}).Error
}

// GetCourseLectureSeries returns the streams of the course that belong to the series.
func (d streamsDao) GetCourseLectureSeries(courseID uint, seriesIdentifier string) ([]model.Stream, error) {
	var res []model.Stream
	err := DB.Where("course_id = ? AND series_identifier = ?", courseID, seriesIdentifier).Find(&res).Error
	return res, err
}

// GetAllStreams returns all streams of the tumlive
func (d streamsDao) GetAllStreams() ([]model.Stream, error) {
	var res []model.Stream
	err := DB.Find(&res).Error
	return res, err
}

// GetRecordedStreamsForExport returns the recorded streams of a course, oldest first, with only
// the columns a download link needs. GetCourseById would also preload progress, sections and
// files of every stream, which an export never reads.
func (d streamsDao) GetRecordedStreamsForExport(ctx context.Context, courseID uint) ([]model.Stream, error) {
	var res []model.Stream
	err := DB.WithContext(ctx).
		Select("id", "course_id", "name", "start", "recording", "playlist_url", "playlist_url_cam", "playlist_url_pres").
		Where("course_id = ? AND recording = ?", courseID, true).
		Order("start asc, id asc").
		Find(&res).Error
	return res, err
}

type StreamWithCourseAndSubtitles struct {
	Name, Description, TeachingTerm, CourseName, Subtitles, Visibility string
	ID, CourseID, Private                                              uint
	Year                                                               int
}

// ExecAllStreamsWithCoursesAndSubtitlesBatched executes f on all streams (batched) with their courses and subtitles preloaded.
func (d streamsDao) ExecAllStreamsWithCoursesAndSubtitlesBatched(f func([]StreamWithCourseAndSubtitles)) {
	var res []StreamWithCourseAndSubtitles
	batchNum := 0
	batchSize := 100
	var numStreams int64
	DB.Where("recording").Model(&model.Stream{}).Count(&numStreams)
	lastSeenId := uint(0)
	for batchSize*batchNum < int(numStreams) {
		err := DB.Raw(`WITH sws AS (
				SELECT streams.id,
                    streams.name,
                    streams.description,
					streams.private as private,
                    c.id as course_id,
                    c.name as course_name,
                    c.teaching_term,
                    c.year,
					c.visibility as visibility,
                    s.content as subtitles,
                    IFNULL(s.stream_id, streams.id) as sid
             	FROM streams
                      JOIN courses c ON c.id = streams.course_id
                      LEFT JOIN subtitles s ON streams.id = s.stream_id
             	WHERE streams.recording AND streams.deleted_at IS NULL AND streams.id > ?
				ORDER BY streams.id ASC
				LIMIT ? 
             	)
			SELECT *, GROUP_CONCAT(subtitles, '\n') AS subtitles FROM sws GROUP BY sid ORDER BY sid;`, lastSeenId, batchSize).Scan(&res).Error
		if err != nil {
			fmt.Println(err)
		}
		if err == nil {
			lastSeenId = res[len(res)-1].ID
		}
		f(res)
		batchNum++
	}
}

func (d streamsDao) GetCurrentLive(ctx context.Context) (currentLive []model.Stream, err error) {
	if streams, found := Cache.Get("AllCurrentlyLiveStreams"); found {
		return streams.([]model.Stream), nil
	}
	var streams []model.Stream
	if err := DB.Find(&streams, "live_now = ?", true).Error; err != nil {
		return nil, err
	}
	Cache.SetWithTTL("AllCurrentlyLiveStreams", streams, 10, time.Second)
	return streams, err
}

// GetLiveStreamsInLectureHall returns all streams that are live and in the lecture hall
func (d streamsDao) GetLiveStreamsInLectureHall(lectureHallId uint) ([]model.Stream, error) {
	var streams []model.Stream
	err := DB.Where("lecture_hall_id = ? AND live_now", lectureHallId).Find(&streams).Error
	return streams, err
}

// GetSoonStartingStreamInfo returns the stream key, course slug and course name of an upcoming stream.
func (d streamsDao) GetSoonStartingStreamInfo(user *model.User, slug string, year int, term string) (string, string, error) {
	var results []struct {
		CourseID  uint
		StreamKey string
		ID        string
		Slug      string
		Start     time.Time
		End       time.Time
	}
	now := time.Now()
	query := DB.Table("streams").
		Select("streams.course_id, streams.stream_key, streams.id, courses.slug, streams.start, streams.end").
		Joins("JOIN course_admins ON course_admins.course_id = streams.course_id").
		Joins("JOIN courses ON courses.id = course_admins.course_id").
		Where("courses.year != 1234 AND streams.deleted_at IS NULL AND courses.deleted_at IS NULL AND course_admins.user_id = ? AND (streams.start <= ? AND streams.end >= ?)", user.ID, now.Add(15*time.Minute), now). // Streams starting in the next 15 minutes or currently running
		Or("courses.year != 1234 AND streams.deleted_at IS NULL AND courses.deleted_at IS NULL AND course_admins.user_id = ? AND (streams.end >= ? AND streams.end <= ?)", user.ID, now.Add(-15*time.Minute), now)      // Streams that just finished in the last 15 minutes

	if slug != "" {
		query = query.Where("courses.slug = ?", slug)
	}
	if year != 0 {
		query = query.Where("courses.year = ?", year)
	}
	if term != "" {
		query = query.Where("courses.teaching_term = ?", term)
	}

	err := query.Order("streams.start ASC").Find(&results).Error
	if err != nil {
		return "", "", err
	}

	if len(results) == 0 {
		stream, course, err := d.CreateOrGetTestStreamAndCourse(user)
		if err != nil {
			return "", "", err
		}
		return stream.StreamKey, fmt.Sprintf("%s-%d", course.Slug, stream.ID), nil
	}

	for _, result := range results {
		if now.After(result.Start) && now.Before(result.End) {
			return result.StreamKey, fmt.Sprintf("%s-%s", result.Slug, result.ID), nil
		}
	}

	result := results[0]
	return result.StreamKey, fmt.Sprintf("%s-%s", result.Slug, result.ID), nil
}

// Helper method to fetch test stream and course for current user.
func (d streamsDao) CreateOrGetTestStreamAndCourse(user *model.User) (model.Stream, model.Course, error) {
	course, err := d.CreateOrGetTestCourse(user)
	if err != nil {
		return model.Stream{}, model.Course{}, err
	}

	var stream model.Stream
	err = DB.FirstOrCreate(&stream, model.Stream{
		CourseID:    course.ID,
		Name:        "Test Stream",
		Description: "This is a test stream",
	}).Error
	if err != nil {
		return model.Stream{}, model.Course{}, err
	}

	stream.Start = time.Now().Add(5 * time.Minute)
	stream.End = time.Now().Add(1 * time.Hour)
	stream.LiveNow = true
	stream.Recording = true
	stream.LiveNowTimestamp = time.Now().Add(5 * time.Minute)
	stream.Private = true
	streamKey := uuid.NewV4().String()
	stream.StreamKey = strings.ReplaceAll(streamKey, "-", "")
	stream.RoomName = "Selfstream"
	stream.LectureHallID = 0
	err = d.SaveStream(&stream)
	if err != nil {
		return model.Stream{}, model.Course{}, err
	}

	return stream, course, err
}

// Helper method to fetch test course for current user.
func (d streamsDao) CreateOrGetTestCourse(user *model.User) (model.Course, error) {
	var course model.Course
	var userName string
	if user.LastName != nil {
		userName = user.Name + " " + *user.LastName + "'s "
	} else {
		userName = user.Name + "'s "
	}

	// Hash the user ID to create a unique slug withouth exposing the user ID
	hasher := sha256.New()
	_, err := fmt.Fprintf(hasher, "%d", user.ID)
	if err != nil {
		return course, err
	}

	hashedUserID := hex.EncodeToString(hasher.Sum(nil))

	err = DB.FirstOrCreate(&course, model.Course{
		UserID:       user.ID,
		Name:         userName + "Test Course",
		TeachingTerm: "W",
		Slug:         "TEST-" + hashedUserID,
		Year:         1234,
		Visibility:   "hidden",
		VODEnabled:   false, // TODO: Change to VODEnabled: true for default testcourse if necessary
		LivePrivate:  true,
		VodPrivate:   true,
	}).Error
	if err != nil {
		return model.Course{}, err
	}

	err = CoursesDao.AddAdminToCourse(NewDaoWrapper().CoursesDao, user.ID, course.ID)
	if err != nil {
		return model.Course{}, err
	}

	return course, nil
}

// SetLectureHall set lecture-halls of streamIds to lectureHallID
func (d streamsDao) SetLectureHall(streamIDs []uint, lectureHallID uint) error {
	// GetStreamByID caches the stream with its hall; without this a moved lecture
	// reads as still in its old hall until the cache expires.
	defer Cache.Clear()
	return DB.Model(&model.Stream{}).Where("id IN ?", streamIDs).Update("lecture_hall_id", lectureHallID).Error
}

// UnsetLectureHall set lecture-halls of streamIds to NULL
func (d streamsDao) UnsetLectureHall(streamIDs []uint) error {
	// GetStreamByID caches the stream with its hall; without this a moved lecture
	// reads as still in its old hall until the cache expires.
	defer Cache.Clear()
	return DB.Model(&model.Stream{}).Where("id IN ?", streamIDs).Update("lecture_hall_id", nil).Error
}

// AssignLectureHall puts the streams in lectureHallID, 0 for none, and makes it the
// hall they are scheduled in, which their lecturers can switch back to after
// self-streaming.
func (d streamsDao) AssignLectureHall(streamIDs []uint, lectureHallID uint) error {
	defer Cache.Clear()
	var hall any
	if lectureHallID != 0 {
		hall = lectureHallID
	}
	return DB.Model(&model.Stream{}).Where("id IN ?", streamIDs).
		Updates(map[string]any{"lecture_hall_id": hall, "scheduled_lecture_hall_id": hall}).Error
}

func (d streamsDao) UpdateStream(stream model.Stream) error {
	defer Cache.Clear()
	err := DB.Model(&stream).Updates(map[string]interface{}{
		"name":         stream.Name,
		"description":  stream.Description,
		"start":        stream.Start,
		"end":          stream.End,
		"chat_enabled": stream.ChatEnabled,
	}).Error
	return err
}

// SaveRunnerJobForStream records that a runner is executing a job for a given stream version.
func (d streamsDao) SaveRunnerJobForStream(streamID uint, version model.StreamVersion, runnerHostname, jobID string) error {
	return DB.Create(&model.StreamRunnerJob{
		StreamID:       streamID,
		Version:        version,
		RunnerHostname: runnerHostname,
		JobID:          jobID,
	}).Error
}

// GetRunnerJobsForStream retrieves all runner jobs currently tracked for a given stream.
func (d streamsDao) GetRunnerJobsForStream(streamID uint) ([]model.StreamRunnerJob, error) {
	var res []model.StreamRunnerJob
	err := DB.Where("stream_id = ?", streamID).Find(&res).Error
	return res, err
}

// ClearRunnerJobsForStream deletes all tracked runner jobs for a stream.
func (d streamsDao) ClearRunnerJobsForStream(streamID uint) error {
	return DB.Unscoped().Where("stream_id = ?", streamID).Delete(&model.StreamRunnerJob{}).Error
}

// ClearRunnerJobForStream deletes the runner job for a specific stream version.
func (d streamsDao) ClearRunnerJobForStream(streamID uint, version model.StreamVersion) error {
	return DB.Unscoped().Where("stream_id = ? AND version = ?", streamID, version).Delete(&model.StreamRunnerJob{}).Error
}

// HasRunnerJobForStreamVersion checks whether a runner job already exists for the given stream and version.
func (d streamsDao) HasRunnerJobForStreamVersion(streamID uint, version model.StreamVersion) (bool, error) {
	var count int64
	err := DB.Model(&model.StreamRunnerJob{}).Where("stream_id = ? AND version = ?", streamID, version).Count(&count).Error
	return count > 0, err
}

// CountRunnerJobsForStream returns the number of runner jobs currently tracked for a stream.
func (d streamsDao) CountRunnerJobsForStream(streamID uint) (int64, error) {
	var count int64
	err := DB.Model(&model.StreamRunnerJob{}).Where("stream_id = ?", streamID).Count(&count).Error
	return count, err
}

// ClearRunnerJobsByHostname deletes all runner jobs assigned to a given runner hostname.
func (d streamsDao) ClearRunnerJobsByHostname(hostname string) error {
	return DB.Unscoped().Where("runner_hostname = ?", hostname).Delete(&model.StreamRunnerJob{}).Error
}

// GetStaleStreams finds streams marked as live that are likely stuck:
// their scheduled end time has long passed, or the runners carrying them have
// gone silent.
//
// A stream with no runner jobs at all is not stale by that fact alone -- it was
// never handed to a runner in the first place -- so it is only reaped once its
// end time has passed.
func (d streamsDao) GetStaleStreams(ctx context.Context) ([]model.Stream, error) {
	var streams []model.Stream
	err := DB.WithContext(ctx).
		Raw(`SELECT DISTINCT s.* FROM streams s
			WHERE s.live_now = true AND s.deleted_at IS NULL AND (
				-- the stream's end time passed more than 10 minutes ago
				s.end < DATE_SUB(NOW(), INTERVAL 10 MINUTE)
				-- or it has runner jobs, and every runner holding one has gone silent
				OR (
					EXISTS (SELECT 1 FROM stream_runner_jobs srj WHERE srj.stream_id = s.id AND srj.deleted_at IS NULL)
					AND NOT EXISTS (
						SELECT 1 FROM stream_runner_jobs srj
						JOIN runners r ON r.hostname = srj.runner_hostname
						WHERE srj.stream_id = s.id AND srj.deleted_at IS NULL
						AND r.last_seen > DATE_SUB(NOW(), INTERVAL 60 SECOND)
					)
				)
			)`).
		Scan(&streams).Error
	return streams, err
}

func (d streamsDao) DeleteSilences(streamID string) error {
	return DB.Delete(&model.Silence{}, "stream_id = ?", streamID).Error
}

func (d streamsDao) UpdateSilences(silences []model.Silence, streamID string) error {
	err := d.DeleteSilences(streamID)
	if err != nil {
		return err
	}
	return DB.Save(&silences).Error
}

func (d streamsDao) SetStreamNotLiveById(streamID uint) error {
	defer Cache.Clear()
	return DB.Debug().Exec("UPDATE `streams` SET `live_now`='0' WHERE id = ?", streamID).Error
}

// SetStreamLiveNowTimestampById stores timestamp when stream is going live.
func (d streamsDao) SetStreamLiveNowTimestampById(streamID uint, liveNowTimestamp time.Time) error {
	defer Cache.Clear()
	return DB.Model(model.Stream{}).Where("id = ?", streamID).Updates(map[string]interface{}{"LiveNowTimestamp": liveNowTimestamp}).Error
}

// SaveEndedState updates the boolean Ended field of a stream model to the value of hasEnded when a stream finishes.
func (d streamsDao) SaveEndedState(streamID uint, hasEnded bool) error {
	defer Cache.Clear()
	return DB.Model(&model.Stream{}).Where("id = ?", streamID).Updates(map[string]interface{}{"Ended": hasEnded}).Error
}

func (d streamsDao) SaveCOMBURL(stream *model.Stream, url string) error {
	Cache.Clear()
	err := DB.Model(stream).Updates(map[string]interface{}{"playlist_url": url, "live_now": 1, "recording": 0}).Error
	Cache.Clear()
	return err
}

func (d streamsDao) SaveCAMURL(stream *model.Stream, url string) error {
	Cache.Clear()
	err := DB.Model(stream).Updates(map[string]interface{}{"playlist_url_cam": url, "live_now": 1, "recording": 0}).Error
	Cache.Clear()
	return err
}

func (d streamsDao) SavePRESURL(stream *model.Stream, url string) error {
	Cache.Clear()
	err := DB.Model(stream).Updates(map[string]interface{}{"playlist_url_pres": url, "live_now": 1, "recording": 0}).Error
	Cache.Clear()
	return err
}

func (d streamsDao) ToggleVisibility(streamId uint, private bool) error {
	defer Cache.Clear()
	return DB.Model(&model.Stream{}).Where("id = ?", streamId).Updates(map[string]interface{}{"private": private}).Error
}

func (d streamsDao) SetDuration(streamID uint, seconds uint32) error {
	defer Cache.Clear()
	return DB.Model(&model.Stream{}).Where("id = ?", streamID).Update("duration", seconds).Error
}

func (d streamsDao) SetThumbInterval(streamID uint, seconds uint32) error {
	defer Cache.Clear()
	return DB.Model(&model.Stream{}).Where("id = ?", streamID).Update("thumb_interval", seconds).Error
}

func (d streamsDao) SetVOD(streamID uint, version model.StreamVersion, url string, vodPrivate bool) error {
	column, ok := map[model.StreamVersion]string{
		model.COMB: "playlist_url",
		model.CAM:  "playlist_url_cam",
		model.PRES: "playlist_url_pres",
	}[version]
	if !ok {
		return fmt.Errorf("unknown stream version %q", version)
	}
	defer Cache.Clear()
	// private comes first: MySQL evaluates assignments left to right, so after
	// recording's it would see the new value and no VOD would count as the first.
	// recording may be NULL, which would make private NULL, and that column is NOT NULL.
	res := DB.Exec("UPDATE streams SET private = private OR (NOT COALESCE(recording, FALSE) AND ?), recording = TRUE, "+column+" = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL",
		vodPrivate, url, time.Now(), streamID)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected > 0 {
		return nil
	}
	// MySQL counts changed rows, not matched ones: a VOD saved again within the
	// millisecond of updated_at changes nothing, yet the stream is there.
	var found int64
	if err := DB.Model(&model.Stream{}).Where("id = ?", streamID).Count(&found).Error; err != nil {
		return err
	}
	if found == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func (d streamsDao) SaveStream(vod *model.Stream) error {
	defer Cache.Clear()
	// todo: what is this?
	err := DB.Model(&vod).Updates(model.Stream{
		Name:             vod.Name,
		Description:      vod.Description,
		CourseID:         vod.CourseID,
		LiveNowTimestamp: vod.LiveNowTimestamp,
		Start:            vod.Start,
		End:              vod.End,
		RoomName:         vod.RoomName,
		RoomCode:         vod.RoomCode,
		EventTypeName:    vod.EventTypeName,
		PlaylistUrl:      vod.PlaylistUrl,
		PlaylistUrlPRES:  vod.PlaylistUrlPRES,
		PlaylistUrlCAM:   vod.PlaylistUrlCAM,
		LiveNow:          vod.LiveNow,
		Recording:        vod.Recording,
		Chats:            vod.Chats,
		Stats:            vod.Stats,
		VodViews:         vod.VodViews,
		StartOffset:      vod.StartOffset,
		EndOffset:        vod.EndOffset,
		Silences:         vod.Silences,
		Files:            vod.Files,
		Duration:         vod.Duration,
		ThumbInterval:    vod.ThumbInterval,
		Private:          vod.Private,
		LectureHallID:    vod.LectureHallID,
		StreamKey:        vod.StreamKey,
	}).Error
	return err
}

func (d streamsDao) RemoveTranscodingProgress(streamVersion model.StreamVersion, streamId uint) error {
	return DB.Unscoped().Where("version = ? AND stream_id = ?", streamVersion, streamId).Delete(&model.TranscodingProgress{}).Error
}

func (d streamsDao) DeleteStream(streamID string) {
	DB.Where("id = ?", streamID).Delete(&model.Stream{})
	Cache.Clear()
}

func (d streamsDao) RemoveStream(streamID string) error {
	err := DB.Where("id = ?", streamID).Delete(&model.Stream{}).Error
	Cache.Clear()
	return err
}

func (d streamsDao) DeleteStreamsWithTumID(ids []uint) {
	// transaction for performance
	_ = DB.Transaction(func(tx *gorm.DB) error {
		for i := range ids {
			tx.Where("tum_online_event_id = ?", ids[i]).Delete(&model.Stream{})
		}
		return nil
	})
}
