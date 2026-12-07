package campusonline

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/TUM-Dev/gocast/pkg/campus/campusonline/internal/gen/org"
)

// orgTreeTTL is how long the organisation tree is reused. It changes a few times a
// year, and loading it takes several requests.
const orgTreeTTL = 24 * time.Hour

// orgTree caches each organisation's children.
type orgTree struct {
	mu       sync.Mutex
	children map[string][]string
	loaded   time.Time
}

// Subtree walks the organisation tree down from the roots. The API only links each
// organisation to its parent, so the whole tree is loaded and cached.
func (c *Client) Subtree(ctx context.Context, rootIDs []string) (map[string]bool, error) {
	children, err := c.orgs.get(ctx, c.org)
	if err != nil {
		return nil, err
	}
	in := map[string]bool{}
	queue := append([]string(nil), rootIDs...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if in[id] {
			continue
		}
		in[id] = true
		queue = append(queue, children[id]...)
	}
	return in, nil
}

func (t *orgTree) get(ctx context.Context, client *org.ClientWithResponses) (map[string][]string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.children != nil && time.Since(t.loaded) < orgTreeTTL {
		return t.children, nil
	}

	params := org.GetOrganisationsParams{Limit: ptr(int32(pageLimit))}
	all, err := collect(func(cursor *string) (*[]org.OrganisationResource, *string, error) {
		params.Cursor = cursor
		resp, err := client.GetOrganisationsWithResponse(ctx, &params)
		if err != nil {
			return nil, nil, fmt.Errorf("list organisations: %w", err)
		}
		if err := check("list organisations", resp.HTTPResponse, resp.Body, resp.JSON200 != nil); err != nil {
			return nil, nil, err
		}
		return resp.JSON200.Items, resp.JSON200.NextCursor, nil
	})
	if err != nil {
		return nil, err
	}

	children := map[string][]string{}
	for _, o := range all {
		if o.Uid != nil && o.ParentUid != nil {
			children[*o.ParentUid] = append(children[*o.ParentUid], *o.Uid)
		}
	}
	t.children, t.loaded = children, time.Now()
	return children, nil
}
