package tools

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/meilisearch/meilisearch-go"

	"github.com/tum-dev/gocast/runner/pkg/mtls"
)

var (
	Cfg Config
	Loc *time.Location
)

func LoadConfig() {
	initCache()
	var err error
	Loc, err = time.LoadLocation("Europe/Berlin")
	if err != nil {
		logger.Error("tools.config.LoadConfig: can't get time.location", "err", err)
	}
	initConfig()
}

const rsaKeySize = 2048

func initConfig() {
	cfgPath, err := loadConfigFile("config", &Cfg)
	switch {
	case errors.Is(err, errConfigNotFound):
		logger.Warn("tools.config.LoadConfig: can't find config file", "err", err)
	case err != nil:
		panic(fmt.Errorf("fatal error config file: %v", err))
	default:
		logger.Info("Using Config file " + cfgPath)
	}

	// set defaults
	if Cfg.JWTKey == nil {
		logger.Info("Generating new JWT key")
		JWTKey, err := rsa.GenerateKey(rand.Reader, rsaKeySize)
		if err != nil {
			logger.Error("Can't generate JWT key", "err", err)
		}
		armoured := string(pem.EncodeToMemory(
			&pem.Block{
				Type:  "RSA PRIVATE KEY",
				Bytes: x509.MarshalPKCS1PrivateKey(JWTKey),
			},
		))
		if cfgPath == "" {
			err = errors.New("no config file to write to")
		} else {
			err = setConfigKey(cfgPath, "jwtKey", armoured)
		}
		if err != nil {
			logger.Warn("Can't write out config ", "err", err)
		}
		jwtKey = JWTKey
	} else {
		k, _ := pem.Decode([]byte(*Cfg.JWTKey))
		key, err := x509.ParsePKCS1PrivateKey(k.Bytes)
		if err != nil {
			logger.Error("Can't parse JWT key", "err", err)
			return
		}
		jwtKey = key
	}
	if Cfg.WikiURL == "" {
		logger.Warn("No Wiki URL found, link cannot be provided on webpage")
	}
	// allow overwriting database host with env var, mainly for testing with docker-compose
	if os.Getenv("DBHOST") != "" {
		Cfg.Db.Host = os.Getenv("DBHOST")
	}
	// Same for meilisearch, which inside docker-compose is a service name, not localhost.
	if host := os.Getenv("MEILIHOST"); host != "" && Cfg.Meili != nil {
		Cfg.Meili.Host = host
	}
	// The campus credentials, so deployments can keep the secret out of config.yaml.
	if id := os.Getenv("CAMPUS_CLIENT_ID"); id != "" {
		Cfg.Campus.ClientID = id
	}
	if secret := os.Getenv("CAMPUS_CLIENT_SECRET"); secret != "" {
		Cfg.Campus.ClientSecret = secret
	}
	if len(Cfg.AllowedReactions) > 0 {
		logger.Debug("Allowed reactions", "reactions", Cfg.AllowedReactions)
	} else {
		logger.Warn("No allowed reactions configured")
	}
}

type Config struct {
	Mail MailConfig `yaml:"mail"`
	Db   struct {
		User     string `yaml:"user"`
		Password string `yaml:"password"`
		Database string `yaml:"database"`
		Host     string `yaml:"host"`
		Port     uint   `yaml:"port"`
		// MaxOpenConns caps the pool. Zero keeps the default of 80, kept below
		// the server's max_connections so a burst queues instead of failing.
		MaxOpenConns int `yaml:"maxOpenConns"`
	} `yaml:"db"`
	Campus struct {
		// BaseURL is the CAMPUSonline REST root; empty means TUM's.
		BaseURL string `yaml:"baseURL"`
		// The OAuth client credentials. CAMPUS_CLIENT_ID and CAMPUS_CLIENT_SECRET
		// override them, so the secret need not be in a file. Without both, the campus
		// features are off.
		ClientID     string    `yaml:"clientID"`
		ClientSecret string    `yaml:"clientSecret"`
		RelevantOrgs *[]string `yaml:"relevantOrgs"`
	} `yaml:"campus"`
	Ldap struct {
		URL         string `yaml:"url"`
		User        string `yaml:"user"`
		Password    string `yaml:"password"`
		BaseDn      string `yaml:"baseDn"`
		UserDn      string `yaml:"userDn"`
		UseForLogin bool   `yaml:"useForLogin"`
	} `yaml:"ldap"`
	Saml *struct {
		IdpMetadataURL string   `yaml:"idpMetadataURL"`
		Cert           string   `yaml:"cert"`
		Privkey        string   `yaml:"privkey"`
		EntityID       string   `yaml:"entityID"`
		RootURLs       []string `yaml:"rootURL"`
		IdpName        string   `yaml:"idpName"`
		IdpColor       string   `yaml:"idpColor"`
	} `yaml:"saml"`
	Paths struct {
		Static string `yaml:"static"`
		Mass   string `yaml:"mass"`
		// Vod is the directory the edge serves as /vod/ (the runner's STORAGE_PATH), mounted
		// into this server for reaping the media of deleted streams. Optional: empty
		// disables reaping.
		Vod      string `yaml:"vod"`
		Branding string `yaml:"branding"`
	} `yaml:"paths"`
	Auths struct {
		SmpUser     string `yaml:"smpUser"` // todo, do we need this? Should this be in the lecture_halls table?
		SmpPassword string `yaml:"smpPassword"`
		PwrCrtlAuth string `yaml:"pwrCrtlAuth"`
		CamAuth     string `yaml:"camAuth"`
		CamAuthSony string `yaml:"camAuthSony"`
	} `yaml:"auths"`
	Alerts *struct {
		Matrix *struct {
			Username    string `yaml:"username"`
			Password    string `yaml:"password"`
			Homeserver  string `yaml:"homeserver"`
			LogRoomID   string `yaml:"logRoomID"`
			AlertRoomID string `yaml:"alertRoomId"`
		} `yaml:"matrix"`
	} `yaml:"alerts"`
	// RunnerTLS switches the gRPC link to the runners to mutual TLS. Leave it out in
	// development. The certificate must carry the name the runners dial (GOCAST_SERVER).
	RunnerTLS    mtls.Files `yaml:"runnerTLS"`
	VoiceService *struct {
		Host      string `yaml:"host"`
		Port      string `yaml:"port"`
		AuthToken string `yaml:"authToken"`
	}
	IngestBase string  `yaml:"ingestBase"`
	WebUrl     string  `yaml:"webUrl"`
	JWTKey     *string `yaml:"jwtKey"`
	Meili      *struct {
		Host   string `yaml:"host"`
		ApiKey string `yaml:"apiKey"`
	} `yaml:"meili"`
	// MetricsPort is the port the Prometheus endpoint listens on, separate from the
	// web port so the metrics are not exposed to the internet. Empty disables it.
	MetricsPort      string   `yaml:"metricsPort"`
	VodURLTemplate   string   `yaml:"vodURLTemplate"`
	CanonicalURL     string   `yaml:"canonicalURL"`
	WikiURL          string   `yaml:"wikiURL"`
	RtmpProxyURL     string   `yaml:"rtmpProxyURL"`
	RtmpProxyService string   `yaml:"rtmpProxyService"`
	AllowedReactions []string `yaml:"allowedReactions"`
}

type MailConfig struct {
	Sender    string `yaml:"sender"`
	Server    string `yaml:"server"`
	SMIMECert string `yaml:"SMIMECert"`
	SMIMEKey  string `yaml:"SMIMEKey"`
	// SMIMEKeyPassword unlocks an encrypted SMIMEKey; leave empty for an unencrypted one.
	SMIMEKeyPassword  string `yaml:"SMIMEKeyPassword"`
	MaxMailsPerMinute int    `yaml:"maxMailsPerMinute"`
}

func (Config) GetJWTKey() *rsa.PrivateKey {
	return jwtKey
}

var ErrMeiliNotConfigured = errors.New("meilisearch is not configured")

func (c Config) GetMeiliClient() (meilisearch.ServiceManager, error) {
	if c.Meili == nil {
		return nil, ErrMeiliNotConfigured
	}
	return meilisearch.New(c.Meili.Host, meilisearch.WithAPIKey(c.Meili.ApiKey)), nil
}

var jwtKey *rsa.PrivateKey

// CookieSecure sets whether to use secure cookies or not, defaults to false in dev mode, true in production
var CookieSecure = false

// VersionTag is the build's version, set from main via ldflags, "development" when
// unstamped. Here rather than in web so the v2 API need not import the frontend it is
// replacing.
var VersionTag = "development"
