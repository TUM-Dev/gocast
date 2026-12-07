package campusonline

import (
	"context"
	"fmt"

	"github.com/TUM-Dev/gocast/pkg/campus/campusonline/internal/gen/org"
)

// Subtree walks the organisation tree down from the roots. The API only links each
// organisation to its parent, so it loads them all.
func (c *Client) Subtree(ctx context.Context, rootIDs []string) (map[string]bool, error) {
	params := org.GetOrganisationsParams{Limit: ptr(int32(pageLimit))}
	all, err := collect(func(cursor *string) (*[]org.OrganisationResource, *string, error) {
		params.Cursor = cursor
		resp, err := c.org.GetOrganisationsWithResponse(ctx, &params)
		if err != nil {
			return nil, nil, fmt.Errorf("list organisations: %w", err)
		}
		if err := check("list organisations", resp.HTTPResponse, resp.Body); err != nil {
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
