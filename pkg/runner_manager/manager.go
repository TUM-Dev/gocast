package runner_manager

import (
	"context"
	"errors"
	"fmt"
	"io"
	log "log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	go_anel_pwrctrl "github.com/RBG-TUM/go-anel-pwrctrl"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
	"gorm.io/gorm"

	"github.com/tum-dev/gocast/runner/pkg/mtls"
	"github.com/tum-dev/gocast/runner/pkg/ptr"
	"github.com/tum-dev/gocast/runner/protobuf"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/TUM-Dev/gocast/pkg/camera"

	"github.com/TUM-Dev/gocast/dao"
	"github.com/TUM-Dev/gocast/model"
	"github.com/TUM-Dev/gocast/tools"
	"github.com/TUM-Dev/gocast/voice-service/pb"
)

// Manager manages communication with runners and handles job distribution
type Manager struct {
	dao        dao.DaoWrapper
	listenAddr string
	logger     *log.Logger
	// tls secures the link to the runners; the zero value leaves it plaintext (development).
	tls mtls.Files

	protobuf.UnimplementedRunnerManagerServiceServer

	streamStartLock sync.Mutex
	// selfStreamLock makes the lookup of a self-stream's job and the start of a new one
	// atomic, so two publishes in quick succession can't both start a job.
	selfStreamLock sync.Mutex
	massStorage    string

	// camPresLock keeps two compositions of one stream's thumbnails from interleaving: the
	// CAM and PRES notifications arrive together and each would compose and replace the row.
	// Composing is quick, so one lock for all streams will do.
	camPresLock sync.Mutex

	subtitleClient pb.SubtitleGeneratorClient
	subtitleAuth   string

	camService      CamService
	camsHandled     map[uint]int // attempts per stream, see maxCameraAttempts
	camsHandledLock sync.Mutex

	lightLock sync.Mutex

	liveStateNotifier LiveStateNotifier
	liveNotified      map[uint]bool
	liveNotifiedLock  sync.Mutex
}

// runnerDispatchTimeout bounds a single stream-start RPC to a runner. dialRunner is lazy,
// so this also covers connection establishment to an unreachable runner.
const runnerDispatchTimeout = 15 * time.Second

type CamService interface {
	For(address string, cameraType model.CameraType) (camera.Cam, error)
}

// LiveStateNotifier is called whenever a stream transitions into or out of the live state,
// so that other parts of the application (e.g. the websocket hub) can react to it.
type LiveStateNotifier func(streamID uint, live bool)

// New returns a new instance of Manager with the given Options
func New(dao dao.DaoWrapper, opts ...Option) *Manager {
	m := Manager{
		dao:        dao,
		listenAddr: ":50056",
		logger: log.New(log.NewJSONHandler(os.Stdout, &log.HandlerOptions{
			Level: log.LevelDebug,
		})).With("service", "runner_manager"),
		streamStartLock: sync.Mutex{},
		camsHandled:     make(map[uint]int),
		liveNotified:    make(map[uint]bool),
	}
	m.applyOpts(opts)
	return &m
}

// Option is a func that applies configuration to the Manager
type Option func(m *Manager)

func (m *Manager) TriggerDueStreams() error {
	// The cron runs this every minute; bound a tick so a wedged runner can't pile up
	// goroutines indefinitely.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	streams, err := m.dao.GetDueStreamsForRunners()
	if err != nil {
		return err
	}
	if len(streams) == 0 {
		return nil
	}
	m.logger.Info("Triggering due streams", "count", len(streams))

	var errs []error

	for _, s := range streams {
		if !tools.TestEnv.AllowsStream(s.CourseID) {
			m.logger.Debug("test env: not starting stream of unlisted course", "stream", s.ID, "course", s.CourseID)
			continue
		}
		lh, err := m.dao.GetLectureHallByID(s.LectureHallID)
		if err != nil {
			errs = append(errs, fmt.Errorf("GetLectureHallByID: %w", err))
			continue
		}
		versions := []protobuf.StreamVersion{
			protobuf.StreamVersion_STREAM_VERSION_COMBINED,
			protobuf.StreamVersion_STREAM_VERSION_PRESENTATION,
			protobuf.StreamVersion_STREAM_VERSION_CAMERA,
		}
		silenceVersion := silenceDetectionVersion(lh)
		for _, version := range versions {
			// Skip if a runner job already exists for this stream+version (prevents double-triggering)
			exists, err := m.dao.StreamsDao.HasRunnerJobForStreamVersion(s.ID, modelStreamVersion(version))
			if err != nil {
				errs = append(errs, fmt.Errorf("HasRunnerJobForStreamVersion: %w", err))
				continue
			}
			if exists {
				m.logger.Debug("skipping already-triggered stream version", "stream", s.ID, "version", version)
				continue
			}

			if err := m.triggerStreamVersion(ctx, s, lh, version, version == silenceVersion); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("failed to start stream: %v", errs)
	}
	return nil
}

// triggerStreamVersion starts one version of a stream on a reserved runner. It owns the
// runner connection for the duration of the call, so that a tick spanning several streams
// and versions doesn't hold one connection open per iteration.
func (m *Manager) triggerStreamVersion(ctx context.Context, s model.Stream, lh model.LectureHall, version protobuf.StreamVersion, detectSilence bool) (err error) {
	ctx, span := startSpan(withStreamTrace(ctx, uint64(s.ID), version), "manager.trigger_stream", streamAttrs(uint64(s.ID), version)...)
	defer endSpan(span, &err)
	runner, client, conn, err := m.getClient(ctx)
	if err != nil {
		return fmt.Errorf("getClient: %w", err)
	}
	defer func() {
		_ = conn.Close()
	}()

	resp, err := m.requestStreamVersion(ctx, s, client, lh, version, detectSilence)
	if err != nil && !errors.Is(err, errNotNoLectureSource) {
		return fmt.Errorf("RequestStream %v: %w", version, err)
	}
	m.logger.With("stream", s.ID, "job", resp.GetJobId(), "version", version).Info("started Stream")
	if resp.GetJobId() != "" {
		if err := m.dao.StreamsDao.SaveRunnerJobForStream(s.ID, modelStreamVersion(version), runner.Hostname, resp.GetJobId()); err != nil {
			return fmt.Errorf("SaveRunnerJobForStream: %w", err)
		}
	}
	return nil
}

// WithListenAddr sets the address the Manager listens on for gRPC connections from the Runner.
// If not applied, the default is used (:50056)
func WithListenAddr(addr string) Option {
	if !strings.HasPrefix(addr, ":") {
		addr = ":" + addr
	}
	return func(m *Manager) {
		m.listenAddr = addr
	}
}

// WithTLS secures the gRPC link to the runners with mutual TLS. Unset files leave it off.
func WithTLS(files mtls.Files) Option {
	return func(m *Manager) {
		m.tls = files
	}
}

func WithMassStorage(path string) Option {
	return func(m *Manager) {
		m.massStorage = path
	}
}

func WithCamService(camService CamService) Option {
	return func(m *Manager) {
		m.camService = camService
	}
}

func WithSubtitleClient(client pb.SubtitleGeneratorClient, auth string) Option {
	return func(m *Manager) {
		m.subtitleClient = client
		m.subtitleAuth = auth
	}
}

// WithLiveStateNotifier registers a callback invoked when a stream starts or stops being live,
// e.g. to notify viewers via websocket.
func WithLiveStateNotifier(notifier LiveStateNotifier) Option {
	return func(m *Manager) {
		m.liveStateNotifier = notifier
	}
}

func (m *Manager) applyOpts(opts []Option) {
	for _, opt := range opts {
		opt(m)
	}
}

func (m *Manager) Run() error {
	lis, err := net.Listen("tcp", m.listenAddr)
	if err != nil {
		return fmt.Errorf("run manager: %v", err)
	}
	serverOpts := []grpc.ServerOption{grpc.KeepaliveParams(keepalive.ServerParameters{
		MaxConnectionIdle:     time.Minute,
		MaxConnectionAge:      time.Minute,
		MaxConnectionAgeGrace: time.Second * 5,
		Time:                  time.Minute * 10,
		Timeout:               time.Second * 20,
	})}
	on, err := m.tls.Enabled()
	if err != nil {
		return fmt.Errorf("run manager: %w", err)
	}
	if on {
		creds, err := m.tls.ServerCredentials()
		if err != nil {
			return fmt.Errorf("run manager: %w", err)
		}
		serverOpts = append(serverOpts, grpc.Creds(creds))
	} else {
		m.logger.Warn("mutual TLS is off: the gRPC link to the runners is unauthenticated and unencrypted")
	}
	grpcServer := grpc.NewServer(serverOpts...)
	protobuf.RegisterRunnerManagerServiceServer(grpcServer, m)
	reflection.Register(grpcServer)
	go func(listener net.Listener) {
		defer func() {
			_ = listener.Close()
		}()
		if err := grpcServer.Serve(lis); err != nil {
			m.logger.Error("failed to serve runner manager", "err", err)
		}
	}(lis)
	return nil
}

func (m *Manager) Register(ctx context.Context, req *protobuf.RegisterRequest) (*protobuf.RegisterResponse, error) {
	m.logger.Info("Register Runner", "d", req)
	if err := m.requirePeer(ctx, req.GetHostname()); err != nil {
		return nil, err
	}
	reg := &model.Runner{
		Hostname:       req.GetHostname(),
		Port:           uint32(req.GetPort()),
		TimeOfRegister: time.Now(),
		Version:        req.GetVersion(),
	}
	recordCert(ctx, reg)
	err := m.dao.RunnerDao.Create(ctx, reg)
	if err != nil {
		return nil, fmt.Errorf("create runner: %v", err)
	}

	// Clean orphaned jobs from previous runner process — the old job UUIDs no longer exist
	// in the new runner. The stale reaper will detect affected streams and set them not-live.
	if err := m.dao.StreamsDao.ClearRunnerJobsByHostname(req.GetHostname()); err != nil {
		m.logger.Error("failed to clear orphaned runner jobs on re-registration", "hostname", req.GetHostname(), "err", err)
	}

	return &protobuf.RegisterResponse{}, nil
}

// requirePeer lets a runner act only under the name its certificate carries, so one runner
// can't take over another's hostname and with it its jobs. Without mutual TLS it allows all.
func (m *Manager) requirePeer(ctx context.Context, hostname string) error {
	if on, _ := m.tls.Enabled(); !on {
		return nil
	}
	return mtls.CheckPeer(ctx, hostname)
}

// recordCert copies what the caller's certificate says onto r. Without mutual TLS there is none
// and r keeps what it has.
func recordCert(ctx context.Context, r *model.Runner) {
	c := mtls.PeerCert(ctx)
	if c == nil {
		return
	}
	notAfter := c.NotAfter
	r.CertSerial = c.SerialNumber.Text(16)
	r.CertFingerprint = mtls.Fingerprint(c)
	r.CertNotAfter = &notAfter
	r.CertNames = strings.Join(c.DNSNames, ",")
}

func (m *Manager) Notify(ctx context.Context, notification *protobuf.Notification) (resp *protobuf.NotificationResponse, err error) {
	// Heartbeats come every few seconds from every runner and are not part of any stream.
	if _, ok := notification.Data.(*protobuf.Notification_Heartbeat); !ok {
		var span trace.Span
		ctx, span = startNotifySpan(ctx, notification)
		defer endSpan(span, &err)
	}
	return m.handleNotification(ctx, notification)
}

func (m *Manager) handleNotification(ctx context.Context, notification *protobuf.Notification) (*protobuf.NotificationResponse, error) {
	switch notification.Data.(type) {
	case *protobuf.Notification_Heartbeat:
		if err := m.requirePeer(ctx, notification.GetHeartbeat().GetHostname()); err != nil {
			return nil, err
		}
		runner, err := m.dao.RunnerDao.Get(ctx, notification.GetHeartbeat().GetHostname())
		if err != nil {
			return nil, lookupError(err, "runner %s", notification.GetHeartbeat().GetHostname())
		}
		newDraining := notification.GetHeartbeat().GetDraining()
		newJobCount := notification.GetHeartbeat().GetJobCount()
		if runner.Draining != newDraining || runner.JobCount != newJobCount {
			m.logger.Info("Runner state changed", "hostname", notification.GetHeartbeat().GetHostname(), "draining", newDraining, "jobCount", newJobCount)
		}
		// Certificates reload on handshake, so a rotation shows up here and not at Register,
		// which a runner does once per start.
		recordCert(ctx, &runner)
		runner.LastSeen = time.Now()
		runner.Draining = newDraining
		runner.JobCount = newJobCount
		err = m.dao.RunnerDao.Update(ctx, &runner)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "update runner: %v", err)
		}
		return &protobuf.NotificationResponse{}, nil
	case *protobuf.Notification_StreamStart:
		return &protobuf.NotificationResponse{}, m.streamStarted(ctx, notification.GetStreamStart())
	case *protobuf.Notification_StreamEnd:
		return &protobuf.NotificationResponse{}, m.streamEnded(ctx, notification.GetStreamEnd())
	case *protobuf.Notification_VodReady:
		return m.handleVODReady(ctx, notification.GetVodReady())
	case *protobuf.Notification_TranscodingProgress:
		return m.handleTranscodingProgress(ctx, notification.GetTranscodingProgress())
	case *protobuf.Notification_VodFailed:
		return m.handleVODFailed(ctx, notification.GetVodFailed())
	case *protobuf.Notification_ThumbnailReady:
		return &protobuf.NotificationResponse{}, m.saveThumbnail(ctx, notification.GetThumbnailReady())
	case *protobuf.Notification_SectionImagesReady:
		return &protobuf.NotificationResponse{}, m.saveSectionImages(ctx, notification.GetSectionImagesReady())
	case *protobuf.Notification_SilenceDetected:
		return &protobuf.NotificationResponse{}, m.saveSilences(ctx, notification.GetSilenceDetected())
	case *protobuf.Notification_DurationProbed:
		return &protobuf.NotificationResponse{}, m.saveDuration(ctx, notification.GetDurationProbed())
	case *protobuf.Notification_SpriteReady:
		return &protobuf.NotificationResponse{}, m.saveSprite(ctx, notification.GetSpriteReady())
	case *protobuf.Notification_WaveformReady:
		return &protobuf.NotificationResponse{}, m.saveWaveform(ctx, notification.GetWaveformReady())
	default:
		return nil, status.Error(codes.Unimplemented, "unsupported notification type")
	}
}

// lookupError is the gRPC status for a failed lookup of the thing described by format. The
// runner retries what it is told is temporary and drops what it is told is permanent, so
// only a record that does not exist may be NotFound: a database that fails for a moment
// must not make the runner give up on a notification (a thumbnail, say) for good.
// Internal, and not Unavailable, because the runner takes the latter for a broken
// connection and replaces it.
func lookupError(err error, format string, args ...any) error {
	what := fmt.Sprintf(format, args...)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return status.Errorf(codes.NotFound, "can't find %s: %v", what, err)
	}
	return status.Errorf(codes.Internal, "can't look up %s: %v", what, err)
}

// ErrNoRunner is returned when no runner is alive and accepting jobs.
var ErrNoRunner = errors.New("no runner is available")

// getClient reserves a runner and dials it. The caller owns the returned connection and
// must close it: an un-closed grpc.ClientConn keeps its resolver and balancer goroutines
// alive for the lifetime of the process. The connection is nil when an error is returned.
func (m *Manager) getClient(ctx context.Context) (model.Runner, protobuf.RunnerServiceClient, *grpc.ClientConn, error) {
	r, err := m.dao.RunnerDao.ReserveRunner(ctx)
	if err != nil {
		return model.Runner{}, nil, nil, fmt.Errorf("reserve available runner: %w", err)
	}
	if r.Hostname == "" {
		// ReserveRunner finds nothing without an error, and dialRunner is lazy, so
		// without this the caller would only see a timeout dialing an empty host.
		return model.Runner{}, nil, nil, ErrNoRunner
	}
	conn, err := m.dialRunner(r)
	if err != nil {
		return model.Runner{}, nil, nil, fmt.Errorf("dial runner: %w", err)
	}
	return r, protobuf.NewRunnerServiceClient(conn), conn, nil
}

// modelStreamVersion maps a protobuf.StreamVersion to the model.StreamVersion used for DB storage.
func modelStreamVersion(version protobuf.StreamVersion) model.StreamVersion {
	switch version {
	case protobuf.StreamVersion_STREAM_VERSION_PRESENTATION:
		return model.PRES
	case protobuf.StreamVersion_STREAM_VERSION_CAMERA:
		return model.CAM
	default:
		return model.COMB
	}
}

func (m *Manager) streamStarted(ctx context.Context, req *protobuf.StreamStartNotification) error {
	// This is usually called in bursts, which introduces a chance for race conditions,
	// where a stream is fetched and overwrites the url that the other requests added.

	stream, err := m.dao.GetStreamByID(ctx, strconv.FormatUint(req.Stream.GetId(), 10))
	if err != nil {
		return err
	}

	m.streamStartLock.Lock()
	switch req.GetStreamVersion() {
	case protobuf.StreamVersion_STREAM_VERSION_COMBINED:
		err = m.dao.StreamsDao.SaveCOMBURL(&stream, *req.Url)
	case protobuf.StreamVersion_STREAM_VERSION_PRESENTATION:
		err = m.dao.StreamsDao.SavePRESURL(&stream, *req.Url)
	case protobuf.StreamVersion_STREAM_VERSION_CAMERA:
		err = m.dao.StreamsDao.SaveCAMURL(&stream, *req.Url)
	}
	m.streamStartLock.Unlock()
	if err != nil {
		return err
	}

	m.notifyLiveState(stream.ID, true)

	// The runner retries a StreamStart until it is acknowledged, and this handler used to
	// answer only after the camera and the lights had been dealt with, which can take many
	// seconds per call and was serialized behind lightLock. The runner's call then timed
	// out or was cut off by the connection's max age, so the notification was sent again,
	// long after the stream had ended in the worst case. Acknowledge as soon as the URL is
	// saved and do the hardware in the background.
	// A start that is delivered after the scheduled end is a leftover retry: ffmpeg is
	// bounded by the end (see the runner's Stream action), so moving the camera or turning
	// on the lights for it would only disturb whatever is happening in the hall now.
	if time.Now().Before(stream.End) {
		go m.setUpHall(context.WithoutCancel(ctx), stream)
	}

	return nil
}

// setUpHall points the camera and turns on the lights for a stream that just started.
// Failures are logged only, they must never keep the stream from going live.
func (m *Manager) setUpHall(ctx context.Context, stream model.Stream) {
	if err := m.handleCamera(ctx, stream); err != nil {
		log.Error("failed to handle camera", "stream", stream.ID, "err", err)
	}
	if err := m.handleLightsOn(stream); err != nil {
		log.Error("failed to turn on lights", "stream", stream.ID, "err", err)
	}
}

// notifyLiveState invokes the configured LiveStateNotifier, making sure viewers are only notified
// once per stream when going live, even though streamStarted is called once per stream version.
func (m *Manager) notifyLiveState(streamID uint, live bool) {
	if m.liveStateNotifier == nil {
		return
	}
	if live {
		m.liveNotifiedLock.Lock()
		alreadyNotified := m.liveNotified[streamID]
		m.liveNotified[streamID] = true
		m.liveNotifiedLock.Unlock()
		if alreadyNotified {
			return
		}
	} else {
		m.liveNotifiedLock.Lock()
		delete(m.liveNotified, streamID)
		m.liveNotifiedLock.Unlock()
	}
	m.liveStateNotifier(streamID, live)
}

var errNotNoLectureSource = fmt.Errorf("no source configured for this lecture hall ip")

func (m *Manager) requestStreamVersion(ctx context.Context, s model.Stream, client protobuf.RunnerServiceClient, lh model.LectureHall, version protobuf.StreamVersion, detectSilence bool) (*protobuf.StreamResponse, error) {
	var ip string
	switch version {
	case protobuf.StreamVersion_STREAM_VERSION_COMBINED:
		ip = lh.CombIP
	case protobuf.StreamVersion_STREAM_VERSION_CAMERA:
		ip = lh.CamIP
	case protobuf.StreamVersion_STREAM_VERSION_PRESENTATION:
		ip = lh.PresIP
	default:
		return nil, fmt.Errorf("invalid stream version %v", version)
	}

	outputOptions := "-c:v libx264 -preset veryfast -tune zerolatency -c:a aac -ar 44100 -b:a 128k -g 60 -bufsize 5000k -maxrate 5000k -b:v 3500k"

	if !s.IsSelfStream() {
		switch lh.StreamProtocol {
		case model.RTSP:
			outputOptions = "-c:a copy -c:v copy -rtsp_transport tcp -preset veryfast -tune zerolatency"
		case model.SRT:
			outputOptions = "-c:a copy -c:v copy -preset veryfast -tune zerolatency"
		}
	}

	var input string
	if !s.IsSelfStream() {
		switch lh.StreamProtocol {
		case model.RTSP:
			input = fmt.Sprintf("rtsp://%s", ip)
		case model.SRT:
			input = fmt.Sprintf("srt://%s", ip)
		default:
			return nil, fmt.Errorf("invalid stream protocol %v", lh.StreamProtocol)
		}
	} else {
		// Lecture is Selfstream
		course, err := m.dao.CoursesDao.GetCourseById(ctx, s.CourseID)
		if err != nil {
			return nil, err
		}
		input = fmt.Sprintf("%s/%s-%d", tools.Cfg.IngestBase, course.Slug, s.ID)
	}
	// Derived from ctx so a cancelled caller still aborts early.
	rctx, cancel := context.WithTimeout(ctx, runnerDispatchTimeout)
	defer cancel()
	return client.RequestStream(rctx, &protobuf.StreamRequest{
		StreamId:            ptr.Take(uint64(s.ID)),
		Version:             ptr.Take(version),
		End:                 timestamppb.New(s.End),
		FfmpegOutputOptions: ptr.Take(outputOptions),
		Input:               ptr.Take(input),
		SelfStream:          ptr.Take(s.IsSelfStream()),
		DetectSilence:       ptr.Take(detectSilence),
	})
}

func (m *Manager) RequestSelfStream(ctx context.Context, stream model.Stream) (err error) {
	version := protobuf.StreamVersion_STREAM_VERSION_COMBINED
	ctx, span := startSpan(withStreamTrace(ctx, uint64(stream.ID), version), "manager.request_self_stream", streamAttrs(uint64(stream.ID), version)...)
	defer endSpan(span, &err)
	if !tools.TestEnv.AllowsStream(stream.CourseID) {
		m.logger.Warn("Stream rejected, course not allowed in test env", "streamId", stream.ID, "course", stream.CourseID)
		return errors.New("stream rejected")
	}
	// reject streams that are more than 30 minutes in the future or more than 30 minutes past
	if !(time.Now().After(stream.Start.Add(time.Minute*-30)) && time.Now().Before(stream.End.Add(time.Minute*30))) {
		m.logger.Warn("Stream rejected, time out of bounds", "streamId", stream.ID)
		return errors.New("stream rejected")
	}

	m.selfStreamLock.Lock()
	defer m.selfStreamLock.Unlock()

	// mediamtx asks for every publish, so a lecturer who reconnects (connection loss, a break)
	// lands here again while the job from their first publish still waits for them. A second
	// job would write the same recording as the first, possibly on another runner.
	running, err := m.selfStreamJobRunning(ctx, stream.ID)
	if err != nil {
		return err
	}
	if running {
		m.logger.Info("self-stream already has a job, not starting another", "stream", stream.ID)
		return nil
	}

	runner, client, conn, err := m.getClient(ctx)
	if err != nil {
		m.logger.Error("Could not get client", "err", err)
		return err
	}
	defer func() {
		_ = conn.Close()
	}()

	resp, err := m.requestStreamVersion(ctx, stream, client, model.LectureHall{}, protobuf.StreamVersion_STREAM_VERSION_COMBINED, true)
	if err != nil && !errors.Is(err, errNotNoLectureSource) {
		m.logger.Error("Could not start selfstream", "err", err)
		return err
	}
	m.logger.With("stream", stream.ID, "job", resp.GetJobId(), "version", model.COMB).Info("started Stream")
	if resp.GetJobId() != "" {
		if err := m.dao.StreamsDao.SaveRunnerJobForStream(stream.ID, model.COMB, runner.Hostname, resp.GetJobId()); err != nil {
			m.logger.Error("Could not save runner job for stream", "err", err)
		}
	}
	return nil
}

// selfStreamRunnerTimeout is how long a runner may be silent before its self-stream job is
// given up on. It is deliberately not Runner.Alive: runners heartbeat every 5 seconds and
// Alive allows exactly 5, so a delayed heartbeat makes a healthy runner look dead for a
// moment, and a reconnect in that moment would start a second job next to the running one.
const selfStreamRunnerTimeout = 30 * time.Second

// selfStreamJobRunning reports whether a live runner holds the combined-version job of a
// stream. Jobs are removed when the runner reports the stream's end, so a job that is still
// there is in flight. One whose runner is gone (silent for selfStreamRunnerTimeout, or deregistered) is
// stale: it is dropped, and false is returned so that the stream gets a new job.
func (m *Manager) selfStreamJobRunning(ctx context.Context, streamID uint) (bool, error) {
	jobs, err := m.dao.StreamsDao.GetRunnerJobsForStream(streamID)
	if err != nil {
		return false, fmt.Errorf("get runner jobs: %w", err)
	}
	for _, job := range jobs {
		if job.Version != model.COMB {
			continue
		}
		runner, err := m.dao.RunnerDao.Get(ctx, job.RunnerHostname)
		if err == nil && time.Since(runner.LastSeen) < selfStreamRunnerTimeout {
			return true, nil
		}
		m.logger.Warn("dropping job of a runner that is gone", "stream", streamID, "runner", job.RunnerHostname, "job", job.JobID)
		if err := m.dao.StreamsDao.ClearRunnerJobForStream(streamID, model.COMB); err != nil {
			return false, fmt.Errorf("clear stale runner job: %w", err)
		}
	}
	return false, nil
}

func (m *Manager) saveThumbnail(ctx context.Context, req *protobuf.ThumbnailReadyNotification) error {
	var fileType model.FileType
	switch req.GetStreamVersion() {
	case protobuf.StreamVersion_STREAM_VERSION_CAMERA:
		fileType = model.FILETYPE_THUMB_LG_CAM
	case protobuf.StreamVersion_STREAM_VERSION_PRESENTATION:
		fileType = model.FILETYPE_THUMB_LG_PRES
	case protobuf.StreamVersion_STREAM_VERSION_COMBINED:
		fileType = model.FILETYPE_THUMB_LG_COMB
	default:
		return status.Errorf(codes.InvalidArgument, "invalid stream version %v", req.GetStreamVersion())
	}

	stream, err := m.dao.StreamsDao.GetStreamByID(ctx, strconv.FormatUint(req.Stream.GetId(), 10))
	if err != nil {
		return lookupError(err, "stream %d", req.Stream.GetId())
	}

	fpath := filepath.Join(m.massStorage, "thumbs", stream.Start.Format("2006/01"), fmt.Sprintf("%d", stream.CourseID))
	fname := fmt.Sprintf("%d_%s.jpeg", stream.ID, req.GetStreamVersion().String())

	file := model.File{
		StreamID: stream.ID,
		// /mass/thumbs/2025/10/500/1024_STREAM_VERSION_COMBINED.jpeg
		Path:     filepath.Join(fpath, fname),
		Filename: fname,
		Type:     fileType,
	}

	err = os.MkdirAll(fpath, 0o755)
	if err != nil {
		return status.Errorf(codes.Internal, "can't make directory: %v", err)
	}

	// Replaced whole, not rewritten in place: the web UI and composeCamPres read these files,
	// and a failed write must not leave the previous thumbnail truncated.
	err = writeFileAtomic(file.Path, func(w io.Writer) error {
		_, err := w.Write(req.GetThumbnail())
		return err
	})
	if err != nil {
		return status.Errorf(codes.Internal, "can't write file: %v", err)
	}

	err = m.dao.FileDao.SetThumbnail(stream.ID, file)
	if err != nil {
		return status.Errorf(codes.Internal, "can't save thumbnail to db: %v", err)
	}

	if fileType == model.FILETYPE_THUMB_LG_CAM || fileType == model.FILETYPE_THUMB_LG_PRES {
		m.composeCamPres(stream.ID, fpath)
	}
	return nil
}

func (m *Manager) handleVODReady(ctx context.Context, notification *protobuf.VODReadyNotification) (*protobuf.NotificationResponse, error) {
	m.logger.Debug("vodReady", "payload", notification)
	streamId := notification.Stream.GetId()
	// The stream was deleted while its VOD was made, which is easy for an upload. The
	// runner retries every error it gets back and retrying cannot bring the stream back,
	// so the notification is acknowledged instead.
	dropDeleted := func() (*protobuf.NotificationResponse, error) {
		m.logger.Warn("dropping VOD for a stream that no longer exists", "stream", streamId)
		return &protobuf.NotificationResponse{}, nil
	}
	stream, err := m.dao.StreamsDao.GetStreamByID(ctx, strconv.FormatUint(streamId, 10))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return dropDeleted()
	}
	if err != nil {
		return nil, err
	}
	var modelVersion model.StreamVersion
	switch notification.GetStreamVersion() {
	case protobuf.StreamVersion_STREAM_VERSION_COMBINED:
		modelVersion = model.COMB
		stream.PlaylistUrl = notification.GetUrl()
	case protobuf.StreamVersion_STREAM_VERSION_PRESENTATION:
		modelVersion = model.PRES
		stream.PlaylistUrlPRES = notification.GetUrl()
	case protobuf.StreamVersion_STREAM_VERSION_CAMERA:
		modelVersion = model.CAM
		stream.PlaylistUrlCAM = notification.GetUrl()
	default:
		return nil, status.Errorf(codes.InvalidArgument, "VOD of stream version %v", notification.GetStreamVersion())
	}
	// The first VOD of a stream follows the course's setting, as it did when workers
	// reported it; SetVOD tells whether it is the first. The course is asked every time,
	// even when this copy says the stream already has a VOD: starting the stream again
	// clears recording after the copy was read, and SetVOD would then take this VOD for
	// the first and leave a private course's lecture public.
	course, err := m.dao.CoursesDao.GetCourseById(ctx, stream.CourseID)
	if err != nil {
		return nil, err
	}
	err = m.dao.StreamsDao.SetVOD(stream.ID, modelVersion, notification.GetUrl(), course.VodPrivate)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return dropDeleted()
	}
	if err != nil {
		return nil, err
	}

	// The conversion is over: the card stops showing it. Before anything that can't be
	// repeated, so that a failure here retries the whole notification.
	if err := m.dao.StreamsDao.RemoveTranscodingProgress(modelVersion, stream.ID); err != nil {
		return nil, status.Errorf(codes.Internal, "can't clear the transcoding progress: %v", err)
	}
	// A browser recording's chunks may go now: its VOD is there.
	if id := notification.GetImportId(); id != "" {
		if err := m.dao.BrowserRecordingDao.ConvertBrowserRecordingImport(ctx, id, time.Now()); err != nil {
			return nil, status.Errorf(codes.Internal, "can't mark the browser recording converted: %v", err)
		}
	}

	if err := m.afterVODReady(ctx, stream.ID); err != nil {
		return nil, err
	}

	err = m.requestSubtitles(ctx, stream, course, modelVersion)
	if err != nil {
		log.Error("failed to request subtitles", "stream", streamId, "version", modelVersion, "err", err)
	}

	return &protobuf.NotificationResponse{}, nil
}

func (m *Manager) requestSubtitles(ctx context.Context, stream model.Stream, course model.Course, version model.StreamVersion) (err error) {
	_, span := startSpan(ctx, "manager.request_subtitles", streamAttrs(uint64(stream.ID), protobufStreamVersion(version))...)
	defer endSpan(span, &err)
	if m.subtitleClient == nil {
		m.logger.Info("skipping subtitle generation, not configured", "stream-id", stream.ID, "version", version)
		return nil // nothing to do
	}
	if course.ShouldGenerateSubtitles(version, stream.LectureHallID) {
		outCtx := context.Background()
		if m.subtitleAuth != "" {
			outCtx = metadata.AppendToOutgoingContext(outCtx, "auth", m.subtitleAuth)
		}
		// sign playlist so that subtitle generator can access it
		err = tools.SetSignedPlaylists(&stream, &model.User{}, false)
		if err != nil {
			log.Error("can't sign playlists for subtitle generation", "err", err)
		}
		var url string
		switch version {
		case model.COMB:
			url = stream.PlaylistUrl
		case model.PRES:
			url = stream.PlaylistUrlPRES
		default:
			url = stream.PlaylistUrlCAM
		}
		_, err = m.subtitleClient.Generate(outCtx, &pb.GenerateRequest{
			StreamId:   int32(stream.ID),
			SourceFile: url,
			Language:   course.Language.String,
		})
		return err
	}
	m.logger.Info("skipping subtitle generation, not eligible", "stream-id", stream.ID, "version", version)
	return nil
}

// maxCameraAttempts is how often the camera is set up for one stream: once per stream
// version, if it keeps failing.
const maxCameraAttempts = 3

// handleCamera takes care of PTZ camera control and positioning on stream start`
func (m *Manager) handleCamera(ctx context.Context, stream model.Stream) (err error) {
	if stream.IsSelfStream() {
		return nil
	}
	ctx, span := startSpan(ctx, "manager.handle_camera", attribute.Int64("stream.id", int64(stream.ID)))
	defer endSpan(span, &err)
	// A StreamStart arrives once per stream version, so a camera that is briefly unreachable
	// gets a few tries. A failed attempt used to clear the mark entirely, which made every
	// redelivered StreamStart move the camera again: several streams of one hall then kept
	// calling their presets against each other every 30 seconds.
	m.camsHandledLock.Lock()
	if m.camsHandled[stream.ID] >= maxCameraAttempts {
		m.camsHandledLock.Unlock()
		return nil
	}
	m.camsHandled[stream.ID]++
	m.camsHandledLock.Unlock()

	defer func() {
		if err == nil {
			// done for good, the other versions' StreamStarts must not move it again
			m.camsHandledLock.Lock()
			m.camsHandled[stream.ID] = maxCameraAttempts
			m.camsHandledLock.Unlock()
		}
	}()

	lh, err := m.dao.GetLectureHallByID(stream.LectureHallID)
	if err != nil {
		return err
	}
	course, err := m.dao.CoursesDao.GetCourseById(ctx, stream.CourseID)
	if err != nil {
		return err
	}
	ctrl, err := m.camService.For(lh.CameraIP, lh.CameraType)
	if err != nil {
		return err
	}
	var pref *model.CameraPresetPreference
	for _, preference := range course.GetCameraPresetPreference() {
		if preference.LectureHallID == stream.LectureHallID {
			pref = &preference
			break
		}
	}

	var p *model.CameraPreset
	for _, preset := range lh.CameraPresets {
		if preset.IsDefault && pref == nil {
			p = &preset
			break
		}
		if pref != nil && preset.PresetID == pref.PresetID {
			p = &preset
			break
		}
	}
	if p != nil {
		return ctrl.SetPreset(p.PresetID)
	}
	return nil
}

// handleLightsOn turns on the lights in the lecture hall when a stream starts
func (m *Manager) handleLightsOn(stream model.Stream) (err error) {
	m.lightLock.Lock()
	defer m.lightLock.Unlock()

	if stream.IsSelfStream() {
		return nil
	}
	lh, err := m.dao.GetLectureHallByID(stream.LectureHallID)
	if err != nil {
		return err
	}
	client := go_anel_pwrctrl.New(lh.PwrCtrlIp, tools.Cfg.Auths.PwrCrtlAuth)
	for i := range 3 {
		err = errors.Join(err, client.TurnOn(i))
	}
	return err
}

// handleLightsOff turns off the lights in the lecture hall when a stream ends if no other streams are live in the same hall
func (m *Manager) handleLightsOff(stream model.Stream) (err error) {
	m.lightLock.Lock()
	defer m.lightLock.Unlock()

	liveStreamsInLectureHall, err := m.dao.StreamsDao.GetLiveStreamsInLectureHall(stream.LectureHallID)
	if err != nil {
		return err
	}
	if len(liveStreamsInLectureHall) > 1 {
		return nil // another stream is live, don't turn off the light
	}
	if len(liveStreamsInLectureHall) == 1 && liveStreamsInLectureHall[0].ID != stream.ID {
		return nil // the one different live stream is not this one, don't turn off the light
	}
	lectureHall, err := m.dao.LectureHallsDao.GetLectureHallByID(stream.LectureHallID)
	if err != nil {
		return err
	}
	client := go_anel_pwrctrl.New(lectureHall.PwrCtrlIp, tools.Cfg.Auths.PwrCrtlAuth)
	for i := range 3 {
		err = errors.Join(err, client.TurnOff(i))
	}
	return err
}

func (m *Manager) streamEnded(ctx context.Context, notification *protobuf.StreamEndNotification) error {
	m.logger.Debug("streamEnd", "payload", notification)
	streamID := uint(notification.GetStream().GetId())
	version := modelStreamVersion(notification.GetStreamVersion())

	// Delete the runner job for this specific version
	if err := m.dao.StreamsDao.ClearRunnerJobForStream(streamID, version); err != nil {
		m.logger.Error("failed to clear runner job for version", "stream", streamID, "version", version, "err", err)
	}

	// Only set stream not-live when all versions have ended
	remaining, err := m.dao.StreamsDao.CountRunnerJobsForStream(streamID)
	if err != nil {
		return fmt.Errorf("count runner jobs: %w", err)
	}
	if remaining > 0 {
		m.logger.Debug("stream version ended, other versions still running", "stream", streamID, "version", version, "remaining", remaining)
		return nil
	}

	if err := m.dao.StreamsDao.SetStreamNotLiveById(streamID); err != nil {
		return err
	}
	m.notifyLiveState(streamID, false)

	stream, err := m.dao.StreamsDao.GetStreamByID(ctx, strconv.FormatUint(notification.GetStream().GetId(), 10))

	m.camsHandledLock.Lock()
	delete(m.camsHandled, streamID)
	m.camsHandledLock.Unlock()

	// A stream deleted while it was running is never found again. Returning the error would make
	// the runner retry this StreamEnd forever, so acknowledge it.
	if errors.Is(err, gorm.ErrRecordNotFound) {
		m.logger.Info("stream ended but no longer exists", "stream", streamID, "version", version)
		return nil
	}
	if err != nil {
		return err
	}

	// In the background for the same reason as in streamStarted: the runner retries a
	// StreamEnd until it is acknowledged, and the power control can be slow or unreachable.
	go func() {
		if err := m.handleLightsOff(stream); err != nil {
			log.Error("failed to turn off lights", "stream", stream.ID, "err", err)
		}
	}()
	return nil
}

// EndStream cancels all runner jobs tracked for the given stream, e.g. when an admin manually
// stops a stream. It is a no-op if no runner jobs are tracked for the stream (e.g. because it
// has already ended).
func (m *Manager) EndStream(ctx context.Context, streamID uint, discardVoD bool) error {
	jobs, err := m.dao.StreamsDao.GetRunnerJobsForStream(streamID)
	if err != nil {
		return fmt.Errorf("get runner jobs for stream: %w", err)
	}

	var errs []error
	for _, job := range jobs {
		if err := m.endRunnerJob(ctx, job, discardVoD); err != nil {
			errs = append(errs, err)
			m.logger.Error("could not end runner job", "stream", streamID, "runner", job.RunnerHostname, "job", job.JobID, "err", err)
			continue
		}
		// Only clear the job record if the runner acknowledged the cancellation
		if err := m.dao.StreamsDao.ClearRunnerJobForStream(streamID, job.Version); err != nil {
			errs = append(errs, fmt.Errorf("clear runner job for stream version %s: %w", job.Version, err))
		}
	}

	// Always set stream not-live — this is the authoritative admin action
	if err := m.dao.StreamsDao.SetStreamNotLiveById(streamID); err != nil {
		errs = append(errs, fmt.Errorf("set stream not live: %w", err))
	}
	// Not-live alone makes the stream due again: TriggerDueStreams picks up every stream that
	// is not live and not ended within 10 minutes of its start, and only skips the ones that
	// still have a runner job — which was just cleared. Mark it ended so it stays stopped.
	if err := m.dao.StreamsDao.SaveEndedState(streamID, true); err != nil {
		errs = append(errs, fmt.Errorf("set stream ended: %w", err))
	}
	m.notifyLiveState(streamID, false)

	stream, err := m.dao.StreamsDao.GetStreamByID(ctx, strconv.FormatUint(uint64(streamID), 10))
	if err == nil {
		m.camsHandledLock.Lock()
		delete(m.camsHandled, streamID)
		m.camsHandledLock.Unlock()
		if err := m.handleLightsOff(stream); err != nil {
			m.logger.Error("failed to turn off lights on EndStream", "stream", streamID, "err", err)
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("end stream: %v", errs)
	}
	return nil
}

func (m *Manager) endRunnerJob(ctx context.Context, job model.StreamRunnerJob, discardVoD bool) (err error) {
	version := protobufStreamVersion(job.Version)
	ctx, span := startSpan(withStreamTrace(ctx, uint64(job.StreamID), version), "manager.end_runner_job",
		append(streamAttrs(uint64(job.StreamID), version), attribute.String("job.id", job.JobID), attribute.Bool("discard_vod", discardVoD))...)
	defer endSpan(span, &err)
	runner, err := m.dao.RunnerDao.Get(ctx, job.RunnerHostname)
	if err != nil {
		return fmt.Errorf("get runner %s: %w", job.RunnerHostname, err)
	}
	conn, err := m.dialRunner(runner)
	if err != nil {
		return fmt.Errorf("dial runner %s: %w", job.RunnerHostname, err)
	}
	defer func() {
		_ = conn.Close()
	}()

	client := protobuf.NewRunnerServiceClient(conn)
	_, err = client.RequestStreamEnd(ctx, &protobuf.StreamEndRequest{
		JobId:      ptr.Take(job.JobID),
		DiscardVod: ptr.Take(discardVoD),
	})
	if err != nil {
		// a job the runner doesn't know is already over, which is what we want anyway
		if status.Code(err) == codes.NotFound {
			m.logger.Info("runner does not know job, considering it ended", "runner", job.RunnerHostname, "job", job.JobID)
			return nil
		}
		return fmt.Errorf("request stream end for job %s: %w", job.JobID, err)
	}
	return nil
}

func (m *Manager) dialRunner(runner model.Runner) (*grpc.ClientConn, error) {
	creds := insecure.NewCredentials()
	on, err := m.tls.Enabled()
	if err != nil {
		return nil, err
	}
	if on {
		if creds, err = m.tls.ClientCredentials(runner.Hostname); err != nil {
			return nil, err
		}
	}
	return grpc.NewClient(fmt.Sprintf("%s:%d", runner.Hostname, runner.Port), grpc.WithTransportCredentials(creds), runnerClientTracing)
}

// ReapStaleStreams finds streams that are stuck in live state and cleans them up.
// This handles the case where the runner crashes and can never deliver StreamEndNotification.
func (m *Manager) ReapStaleStreams() {
	ctx := context.Background()
	streams, err := m.dao.StreamsDao.GetStaleStreams(ctx)
	if err != nil {
		m.logger.Error("failed to get stale streams", "err", err)
		return
	}
	for _, s := range streams {
		m.logger.Warn("reaping stale stream", "stream", s.ID, "name", s.Name)
		if err := m.dao.StreamsDao.SetStreamNotLiveById(s.ID); err != nil {
			m.logger.Error("failed to set stale stream not-live", "stream", s.ID, "err", err)
		}
		if err := m.dao.StreamsDao.ClearRunnerJobsForStream(s.ID); err != nil {
			m.logger.Error("failed to clear runner jobs for stale stream", "stream", s.ID, "err", err)
		}
		m.notifyLiveState(s.ID, false)

		m.camsHandledLock.Lock()
		delete(m.camsHandled, s.ID)
		m.camsHandledLock.Unlock()

		if err := m.handleLightsOff(s); err != nil {
			m.logger.Error("failed to turn off lights for stale stream", "stream", s.ID, "err", err)
		}
	}
}

func (m *Manager) UpdateLights() {
	res, err := m.dao.GetLiveStateForPwrCtrl()
	if err != nil {
		m.logger.Error("Couldn't get the power control live state.", "Err", err)
		return
	}

	for _, r := range res {
		if r.PwrCtrlIP == "" {
			continue
		}
		client := go_anel_pwrctrl.New(r.PwrCtrlIP, tools.Cfg.Auths.PwrCrtlAuth)
		for i := range 3 {
			if r.NumLive > 0 {
				err = client.TurnOn(i)
				if err != nil {
					m.logger.Warn("Couldn't set the power control to on", "Err", err, "ip", r.PwrCtrlIP)
				}
			} else {
				err = client.TurnOff(i)
				if err != nil {
					m.logger.Warn("Couldn't set the power control to off", "Err", err, "ip", r.PwrCtrlIP)
				}
			}
		}
	}
}
