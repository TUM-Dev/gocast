// Package campusonline implements the pkg/campus interfaces for CAMPUSonline's REST API.
// The clients in internal/gen are generated from spec/; see the README.
package campusonline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"

	"github.com/TUM-Dev/gocast/pkg/campus"
	"github.com/TUM-Dev/gocast/pkg/campus/campusonline/internal/gen/account"
	"github.com/TUM-Dev/gocast/pkg/campus/campusonline/internal/gen/appointment"
	"github.com/TUM-Dev/gocast/pkg/campus/campusonline/internal/gen/course"
	"github.com/TUM-Dev/gocast/pkg/campus/campusonline/internal/gen/facilities"
	"github.com/TUM-Dev/gocast/pkg/campus/campusonline/internal/gen/org"
)

// DefaultBaseURL is TUM's production instance.
const DefaultBaseURL = "https://campus.tum.de/tumonline/co"

// pageLimit is the largest page the API serves.
const pageLimit = 1000

// batchSize caps the IDs sent in one query string.
const batchSize = 100

var (
	_ campus.Catalog     = (*Client)(nil)
	_ campus.Schedule    = (*Client)(nil)
	_ campus.Enrollments = (*Client)(nil)
	_ campus.Staff       = (*Client)(nil)
	_ campus.Orgs        = (*Client)(nil)
)

type Config struct {
	// BaseURL is the instance's REST root, the part before /co-tm-core. Empty means
	// DefaultBaseURL.
	BaseURL      string
	ClientID     string
	ClientSecret string
	// Location is the university's time zone, in which the API's times are given.
	Location *time.Location
	// HTTPClient is the transport under the OAuth client. Empty means http.DefaultClient.
	HTTPClient *http.Client
}

// Client talks to one CAMPUSonline instance. It is safe for concurrent use.
type Client struct {
	loc         *time.Location
	course      *course.ClientWithResponses
	appointment *appointment.ClientWithResponses
	account     *account.ClientWithResponses
	facilities  *facilities.ClientWithResponses
	org         *org.ClientWithResponses

	functions lectureshipFunctions
	orgs      orgTree
}

func New(cfg Config) (*Client, error) {
	if cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, errors.New("campusonline: client id and secret are required")
	}
	if cfg.Location == nil {
		return nil, errors.New("campusonline: a location is required")
	}
	base := strings.TrimSuffix(cfg.BaseURL, "/")
	if base == "" {
		base = DefaultBaseURL
	}

	// Every service hands out the same token. Its scopes are fixed per client on the
	// server, which ignores a requested scope, so none is sent.
	tokens := clientcredentials.Config{
		ClientID:     cfg.ClientID,
		ClientSecret: cfg.ClientSecret,
		TokenURL:     base + "/co-tm-core/swagger/token",
	}
	ctx := context.Background()
	if cfg.HTTPClient != nil {
		ctx = context.WithValue(ctx, oauth2.HTTPClient, cfg.HTTPClient)
	}
	httpClient := tokens.Client(ctx)

	c := &Client{loc: cfg.Location}
	var err error
	if c.course, err = course.NewClientWithResponses(base+"/co-tm-core/course/api", course.WithHTTPClient(httpClient)); err != nil {
		return nil, err
	}
	if c.appointment, err = appointment.NewClientWithResponses(base+"/co-res-core/appointment/api", appointment.WithHTTPClient(httpClient)); err != nil {
		return nil, err
	}
	if c.account, err = account.NewClientWithResponses(base+"/co-auth/account/api", account.WithHTTPClient(httpClient)); err != nil {
		return nil, err
	}
	if c.facilities, err = facilities.NewClientWithResponses(base+"/co-brm-core/facilities/api", facilities.WithHTTPClient(httpClient)); err != nil {
		return nil, err
	}
	if c.org, err = org.NewClientWithResponses(base+"/co-brm-core/org/api", org.WithHTTPClient(httpClient)); err != nil {
		return nil, err
	}
	return c, nil
}

// check turns a non-200 response into an error naming the operation. decoded is
// whether the client parsed the body: it only does for a JSON content type, and a
// gateway's HTML page with 200 would leave the typed body nil.
func check(op string, resp *http.Response, body []byte, decoded bool) error {
	if resp == nil {
		return fmt.Errorf("%s: no response", op)
	}
	if resp.StatusCode == http.StatusOK {
		if !decoded {
			return fmt.Errorf("%s: HTTP 200 without a JSON body (%s)", op, resp.Header.Get("Content-Type"))
		}
		return nil
	}
	var problem struct {
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	if json.Unmarshal(body, &problem) == nil && (problem.Title != "" || problem.Detail != "") {
		return fmt.Errorf("%s: HTTP %d: %s: %s", op, resp.StatusCode, problem.Title, problem.Detail)
	}
	// TUM's gateway answers an endpoint the client is not allowed through with an HTML
	// "Nicht freigegeben" page and 503, which reads like an outage but is a permission.
	if resp.StatusCode == http.StatusServiceUnavailable && strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		return fmt.Errorf("%s: HTTP 503: the endpoint is probably not released for this client", op)
	}
	return fmt.Errorf("%s: HTTP %d", op, resp.StatusCode)
}

// collect follows nextCursor until the last page.
func collect[T any](fetch func(cursor *string) (items *[]T, next *string, err error)) ([]T, error) {
	var all []T
	var cursor *string
	for {
		items, next, err := fetch(cursor)
		if err != nil {
			return nil, err
		}
		if items != nil {
			all = append(all, *items...)
		}
		if next == nil || *next == "" {
			return all, nil
		}
		cursor = next
	}
}

// batches splits ids into chunks of at most batchSize.
func batches(ids []string) [][]string {
	var out [][]string
	for len(ids) > batchSize {
		out = append(out, ids[:batchSize])
		ids = ids[batchSize:]
	}
	if len(ids) > 0 {
		out = append(out, ids)
	}
	return out
}

func ptr[T any](v T) *T { return &v }

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

// i18n picks the German text, as GoCast's course names are German, or else English.
func i18n(v *map[string]string) string {
	if v == nil {
		return ""
	}
	if s := (*v)["de"]; s != "" {
		return s
	}
	return (*v)["en"]
}
