package apiv2

import (
	"context"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc"

	protobuf "github.com/TUM-Dev/gocast/apiv2/protobuf/server"
	"github.com/TUM-Dev/gocast/model"
)

// service is how one of the API's services is served over gRPC, exposed over REST,
// and policed. Kept together so adding a service is one edit rather than three, the
// forgettable one being the policy.
type service struct {
	desc     *grpc.ServiceDesc
	register func(grpc.ServiceRegistrar, *API)
	gateway  func(context.Context, *runtime.ServeMux, string, []grpc.DialOption) error
	policies map[string]accessPolicy
}

// services is the whole API. The order is the order the docs read in.
var services = []service{
	{
		desc:     &protobuf.MetaService_ServiceDesc,
		register: func(s grpc.ServiceRegistrar, a *API) { protobuf.RegisterMetaServiceServer(s, a) },
		gateway:  protobuf.RegisterMetaServiceHandlerFromEndpoint,
		policies: map[string]accessPolicy{
			"healthCheck":            public,
			"getFrontendConfig":      public,
			"getSemesters":           public,
			"getServerNotifications": public,
			"getInfoPage":            public,
			"listInfoPages":          public,
			"getNotifications":       authenticated,
			"getIntegration":         integrationOnly,
		},
	},
	{
		desc:     &protobuf.IntegrationService_ServiceDesc,
		register: func(s grpc.ServiceRegistrar, a *API) { protobuf.RegisterIntegrationServiceServer(s, a) },
		gateway:  protobuf.RegisterIntegrationServiceHandlerFromEndpoint,
		policies: map[string]accessPolicy{
			"redeemIntegrationAuthorization": integrationOnly,
			"getIntegrationGrant":            integrationOnly,
			"revokeIntegrationGrant":         integrationOnly,
			"getIntegrationRecording":        integrationOnly,
			"createIntegrationUpload":        integrationOnly,
			"deleteIntegrationRecording":     integrationOnly,
		},
	},
	{
		desc:     &protobuf.UserService_ServiceDesc,
		register: func(s grpc.ServiceRegistrar, a *API) { protobuf.RegisterUserServiceServer(s, a) },
		gateway:  protobuf.RegisterUserServiceHandlerFromEndpoint,
		policies: map[string]accessPolicy{
			// Drive the login page itself.
			"getLoginOptions": public,
			"resetPassword":   public,
			// The mailed key is the credential; the page shows nothing without it.
			"checkPasswordResetKey": public,
			"setPasswordByResetKey": public,
			// Refused by the handler as soon as any user exists.
			"createFirstUser": public,

			// The rest act on one particular account.
			"getUser":            authenticated,
			"updateUserSettings": authenticated,
			"exportPersonalData": authenticated,
		},
	},
	{
		desc:     &protobuf.CourseService_ServiceDesc,
		register: func(s grpc.ServiceRegistrar, a *API) { protobuf.RegisterCourseServiceServer(s, a) },
		gateway:  protobuf.RegisterCourseServiceHandlerFromEndpoint,
		policies: map[string]accessPolicy{
			// Browsing; the handlers filter by visibility.
			"getPublicCourses": public,
			// Anonymous callers find public courses; the handler narrows by the caller.
			"search": public,
			// The course token mailed to a lecturer is the credential.
			"getCourseByToken": public,
			"getCourseBySlug":  public,
			"getLiveCourses":   public,

			// The token alone left anonymous opt-ins that no one would own up to; a
			// session puts a name on the audit entry.
			"optInCourseByToken":  authenticated,
			"optOutCourseByToken": authenticated,

			// Tied to one account's enrolments and pins.
			"getUserCourses":   authenticated,
			"getPinnedCourses": authenticated,
			"getPinForCourse":  authenticated,
			"pinCourse":        authenticated,

			// The course's own statistics, for its lecturers.
			"getCourseStats":    requiresCourseAdmin(),
			"exportCourseStats": requiresCourseAdmin(),
			// The handler also checks the lecture is the course's.
			"getLectureStats": requiresCourseAdmin(),

			// Any lecturer may start a course; the creator becomes its administrator.
			"createCourse":           requires(model.PermLecture),
			"searchTumOnlineCourses": requires(model.PermLecture),

			// The schedule filters to the caller's own courses itself; the hall names
			// are what the template showed every lecturer.
			"getSchedule":              requires(model.PermLecture),
			"listScheduleLectureHalls": requires(model.PermLecture),
			// The handler also checks the lecture is the course's, and that only a
			// server administrator sets its lecture hall.
			"updateLecture": requiresCourseAdmin(),

			// Lecture management. Each handler also checks the lecture is the
			// course's; copyLecture checks the caller administers the target too.
			// Changing a lecture hall -- updateLectureSeries with a hall, and
			// updateLecturesLectureHall always -- also needs a server administrator,
			// checked in the handler since the policy cannot see which fields are set.
			"listCourseLecturesAdmin":   requiresCourseAdmin(),
			"listCourseAudits":          requiresCourseAdmin(),
			"updateLecturesLectureHall": requiresCourseAdmin(),
			"updateLectureSeries":       requiresCourseAdmin(),
			"updateLectureSeriesTime":   requiresCourseAdmin(),
			"deleteLectures":            requiresCourseAdmin(),
			"deleteLectureSeries":       requiresCourseAdmin(),
			"copyLecture":               requiresCourseAdmin(),
			// The handler also refuses a hall for a VOD upload, and an
			// unknown one.
			"createLectures": requiresCourseAdmin(),

			// ----- Course administration -----
			// The course page, for its administrators. The handlers also refuse
			// course 0, which the statistics queries read as every course.
			"getCourseAdmin":               requiresCourseAdmin(),
			"listCourseIntegrationGrants":  requiresCourseAdmin(),
			"revokeCourseIntegrationGrant": requiresCourseAdmin(),
			// Not course-scoped: the user picks the course on the consent page, and the
			// handler checks they own it or are an explicit administrator of it.
			"getIntegrationAuthorization":     authenticated,
			"decideIntegrationAuthorization":  authenticated,
			"updateCourseSettings":            requiresCourseAdmin(),
			"copyCourse":                      requiresCourseAdmin(),
			"deleteCourse":                    requiresCourseAdmin(),
			"redoCoursePostProcessing":        requiresCourseAdmin(),
			"exportCourseVideos":              requiresCourseAdmin(),
			"listCourseAdmins":                requiresCourseAdmin(),
			"addCourseAdmin":                  requiresCourseAdmin(),
			"removeCourseAdmin":               requiresCourseAdmin(),
			"listCourseLectureHallSettings":   requiresCourseAdmin(),
			"updateCourseLectureHallSettings": requiresCourseAdmin(),
			"listCourseParticipants":          requiresCourseAdmin(),
			"inviteCourseParticipants":        requiresCourseAdmin(),
			"lookupUsersForCourse":            requiresCourseAdmin(),
			"enrolCourseParticipant":          requiresCourseAdmin(),
			// Course-scoped, unlike searchUsers: a course's lecturers lack
			// users.manage, and this answers only names, logins and roles.
			"searchUsersForCourse": requiresCourseAdmin(),
			// The caller's own courses, for the sidebar; any lecturer.
			"listAdministeredCourses": requires(model.PermLecture),

			// A lecture's content. Each handler also checks the lecture is the
			// course's, and a section or file named is the lecture's. The uploads beside
			// the gateway (lecture_upload.go) are authorized the same way in code.
			"createLectureSections":         requiresCourseAdmin(),
			"updateLectureSection":          requiresCourseAdmin(),
			"deleteLectureSection":          requiresCourseAdmin(),
			"deleteLectureAttachment":       requiresCourseAdmin(),
			"deleteLectureThumbnail":        requiresCourseAdmin(),
			"requestLectureSubtitles":       requiresCourseAdmin(),
			"getLectureTranscodingProgress": requiresCourseAdmin(),
			"requestLectureWaveform":        requiresCourseAdmin(),
			"getLectureWaveform":            requiresCourseAdmin(),
			"cutLecture":                    requiresCourseAdmin(),
			"getLectureCut":                 requiresCourseAdmin(),
			"retryLectureCut":               requiresCourseAdmin(),
			"abandonLectureCut":             requiresCourseAdmin(),
			// Its chunks go beside the gateway (browser_recording.go), authorized by
			// the ticket this hands out.
			"createBrowserRecording":   requiresCourseAdmin(),
			"getBrowserRecording":      requiresCourseAdmin(),
			"listBrowserRecordings":    requiresCourseAdmin(),
			"finalizeBrowserRecording": requiresCourseAdmin(),
			"abandonBrowserRecording":  requiresCourseAdmin(),
		},
	},
	{
		desc:     &protobuf.StreamService_ServiceDesc,
		register: func(s grpc.ServiceRegistrar, a *API) { protobuf.RegisterStreamServiceServer(s, a) },
		gateway:  protobuf.RegisterStreamServiceHandlerFromEndpoint,
		policies: map[string]accessPolicy{
			// Watching; authorizeUserForStreamCourse checks the course.
			"getStream":         public,
			"getVideoSections":  public,
			"getStreamPlaylist": public,
			"getSubtitles":      public,
			"getThumbs":         public,

			// One account's progress and bookmarks.
			"getProgressBatch": authenticated,
			"updateProgress":   authenticated,
			"addBookmark":      authenticated,
			"getBookmarks":     authenticated,
			"updateBookmark":   authenticated,
			"deleteBookmark":   authenticated,

			// Moves a lecture hall's camera; the handler checks the stream is the
			// course's and takes the hall from it.
			"switchCameraPreset": requiresCourseAdmin(),

			// The watch page. The reads and the seek report are open to whoever may
			// watch the stream; the handlers decide that with
			// authorizeUserForStreamCourse, as for getStream. Reacting and reporting
			// a problem are for signed-in viewers -- reporting was administrators-only
			// in v1, which students' reports ran into as a 403.
			"getStreamWatch":             public,
			"listAllowedStreamReactions": public,
			"reportStreamSeek":           public,
			"getStreamSeekHeatmap":       public,
			"searchStreamSubtitles":      public,
			"addStreamReaction":          authenticated,
			"reportStreamIssue":          authenticated,
			// Ends the broadcast of a lecture hall; the handler checks the stream is
			// the course's and live.
			"endStream": requiresCourseAdmin(),
		},
	},
	{
		desc:     &protobuf.ChatService_ServiceDesc,
		register: func(s grpc.ServiceRegistrar, a *API) { protobuf.RegisterChatServiceServer(s, a) },
		gateway:  protobuf.RegisterChatServiceHandlerFromEndpoint,
		policies: map[string]accessPolicy{
			// Whoever may watch the stream may read its chat, signed in or not:
			// authorizeUserForStreamCourse decides, as for the stream itself. The
			// handlers narrow what each caller sees.
			"listChatMessages": public,
			"getActivePoll":    public,
			"listChatUsers":    public,
			// For the course's administrators; the handler checks, since the request
			// names a stream rather than a course.
			"listPolls": authenticated,
			// Writes: only a signed-in user writes. The handlers add what the policy
			// cannot say, that the stream's course admits the caller and its chat is on.
			"sendChatMessage":    authenticated,
			"toggleChatReaction": authenticated,
			"votePoll":           authenticated,
			// Moderation: the handlers check the caller administers the stream's
			// course, since the requests name a stream rather than a course.
			"approveChatMessage": authenticated,
			"retractChatMessage": authenticated,
			"deleteChatMessage":  authenticated,
			"resolveChatMessage": authenticated,
			"startChatPoll":      authenticated,
			"closeChatPoll":      authenticated,
		},
	},
	{
		desc:     &protobuf.AdminService_ServiceDesc,
		register: func(s grpc.ServiceRegistrar, a *API) { protobuf.RegisterAdminServiceServer(s, a) },
		gateway:  protobuf.RegisterAdminServiceHandlerFromEndpoint,
		policies: map[string]accessPolicy{
			// Runners belong to no course, so administering them is the server-wide
			// permission and nothing narrower. The handlers add no check of their own.
			"listRunners":  requires(model.PermAdministerServer),
			"deleteRunner": requires(model.PermAdministerServer),

			// Accounts are a different permission from the rest of the service. Both
			// belong to admins today; the split is what makes an operator role a
			// change to the role table rather than to every call site.
			"listStaff":      requires(model.PermManageUsers),
			"searchUsers":    requires(model.PermManageUsers),
			"createUser":     requires(model.PermManageUsers),
			"updateUserRole": requires(model.PermManageUsers),
			"deleteUser":     requires(model.PermManageUsers),

			// Info pages belong to no course, same as runners.
			"listInfoPagesAdmin": requires(model.PermAdministerServer),
			"createInfoPage":     requires(model.PermAdministerServer),
			"updateInfoPage":     requires(model.PermAdministerServer),
			"deleteInfoPage":     requires(model.PermAdministerServer),

			"listIntegrations":     requires(model.PermAdministerServer),
			"createIntegration":    requires(model.PermAdministerServer),
			"rotateIntegrationKey": requires(model.PermAdministerServer),
			"revokeIntegrationKey": requires(model.PermAdministerServer),

			// Maintenance operations belong to no course, same as runners.
			"listMaintenanceCronJobs":             requires(model.PermAdministerServer),
			"runMaintenanceCronJob":               requires(model.PermAdministerServer),
			"listMaintenanceTranscodingFailures":  requires(model.PermAdministerServer),
			"deleteMaintenanceTranscodingFailure": requires(model.PermAdministerServer),
			"listMaintenanceEmailFailures":        requires(model.PermAdministerServer),
			"deleteMaintenanceEmailFailure":       requires(model.PermAdministerServer),
			"reapDeletedMedia":                    requires(model.PermAdministerServer),

			// Course import reaches TUMonline directly and creates courses outright;
			// server-wide, same as runners and info pages.
			"searchCourseImportSchedule": requires(model.PermAdministerServer),
			"importCourseImportCourses":  requires(model.PermAdministerServer),
			// A token makes rtmp-proxy start streams as the account that issued it, so
			// issuing one stays behind the same permission as the accounts themselves.
			"listTokens":  requires(model.PermManageUsers),
			"createToken": requires(model.PermManageUsers),
			"deleteToken": requires(model.PermManageUsers),
			// Server notifications belong to no course, same as runners.
			"listServerNotificationsAdmin": requires(model.PermAdministerServer),
			"createServerNotification":     requires(model.PermAdministerServer),
			"updateServerNotification":     requires(model.PermAdministerServer),
			"deleteServerNotification":     requires(model.PermAdministerServer),
			// Notifications belong to no course, same as runners and info pages.
			"listNotificationsAdmin": requires(model.PermAdministerServer),
			"createNotification":     requires(model.PermAdministerServer),
			"deleteNotification":     requires(model.PermAdministerServer),
			// The audit log spans every course and the server itself, so it takes the
			// same permission as runners and info pages rather than a course-scoped one.
			"listAudits": requires(model.PermAdministerServer),
			// Server-wide statistics, same permission the old /admin/server-stats
			// route required.
			"getServerStats":    requires(model.PermAdministerServer),
			"exportServerStats": requires(model.PermAdministerServer),
			// Lecture halls belong to no course, same as runners and info pages.
			"listLectureHallsAdmin":          requires(model.PermAdministerServer),
			"createLectureHallAdmin":         requires(model.PermAdministerServer),
			"updateLectureHallAdmin":         requires(model.PermAdministerServer),
			"deleteLectureHallAdmin":         requires(model.PermAdministerServer),
			"refreshLectureHallPresetsAdmin": requires(model.PermAdministerServer),
			"setDefaultCameraPresetAdmin":    requires(model.PermAdministerServer),
			"takeCameraPresetSnapshotAdmin":  requires(model.PermAdministerServer),
		},
	},
}
