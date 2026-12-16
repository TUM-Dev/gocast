package campusonline

import (
	"context"
	"fmt"
	"sync"

	"golang.org/x/sync/errgroup"

	"github.com/TUM-Dev/gocast/pkg/campus"
	"github.com/TUM-Dev/gocast/pkg/campus/campusonline/internal/gen/account"
	"github.com/TUM-Dev/gocast/pkg/campus/campusonline/internal/gen/course"
)

// Claims are only embedded when both expand and claim are sent; either alone is
// silently ignored. A claim the endpoint does not list answers 404.
var personClaims = ptr("personClaims")

const (
	mainLecturer = "MAIN_LECTURER"
	lecturer     = "LECTURER"
)

// accountLookups caps the account queries in flight at once.
const accountLookups = 4

// lectureshipRank orders the functions a person can hold in one course, so the one
// that matters most is kept when they hold several.
var lectureshipRank = map[string]int{mainLecturer: 0, lecturer: 1, "ASSISTANT": 2, "SUPERVISOR": 3, "TUTOR": 4}

func (c *Client) Participants(ctx context.Context, courseID string) ([]campus.Person, error) {
	resp, err := c.course.CourseRegistrationRestServiceGetCourseRegistrationsWithResponse(ctx, &course.CourseRegistrationRestServiceGetCourseRegistrationsParams{
		CourseUid: []string{courseID},
		Expand:    personClaims,
		Claim: &[]course.CourseRegistrationSelectableClaim{
			course.CourseRegistrationSelectableClaimCOCLAIMMATRICULATIONNUMBER,
			course.CourseRegistrationSelectableClaimCOCLAIMNAME,
		},
		RegistrationStatus: &[]course.CourseRegistrationStatusType{course.FIX},
	})
	if err != nil {
		return nil, fmt.Errorf("get registrations of %s: %w", courseID, err)
	}
	if err := check("get registrations of "+courseID, resp.HTTPResponse, resp.Body, resp.JSON200 != nil); err != nil {
		return nil, err
	}

	items := deref(resp.JSON200.Items)
	people := make([]campus.Person, 0, len(items))
	for _, r := range items {
		p := campus.Person{ID: r.PersonUid}
		if claims := r.PersonClaims; claims != nil {
			p.MatriculationNumber = claims.MatriculationNumber
			p.GivenName = claims.GivenName
			p.Surname = claims.Surname
		}
		people = append(people, p)
	}
	return people, nil
}

func (c *Client) Contacts(ctx context.Context, courseID string) ([]campus.Contact, error) {
	resp, err := c.course.LectureshipRestServiceGetLectureshipsWithResponse(ctx, &course.LectureshipRestServiceGetLectureshipsParams{
		CourseUid: &[]string{courseID},
		Expand:    personClaims,
		Claim:     &[]course.LectureshipSelectableClaim{course.LectureshipSelectableClaimCOCLAIMNAME},
	})
	if err != nil {
		return nil, fmt.Errorf("get lectureships of %s: %w", courseID, err)
	}
	if err := check("get lectureships of "+courseID, resp.HTTPResponse, resp.Body, resp.JSON200 != nil); err != nil {
		return nil, err
	}

	// A person has one lectureship per course group they teach.
	byPerson := map[string]course.LectureshipResource{}
	var order []string
	for _, l := range deref(resp.JSON200.Items) {
		kept, seen := byPerson[l.PersonUid]
		if !seen {
			order = append(order, l.PersonUid)
		}
		if !seen || rank(l.FunctionKey) < rank(kept.FunctionKey) {
			byPerson[l.PersonUid] = l
		}
	}
	if len(order) == 0 {
		return nil, nil
	}

	// Lectureships carry no email claim; the account API has the addresses.
	accounts, err := c.accounts(ctx, order)
	if err != nil {
		return nil, err
	}
	names, err := c.functions.names(ctx, c.course)
	if err != nil {
		return nil, err
	}

	contacts := make([]campus.Contact, 0, len(order))
	for _, id := range order {
		l := byPerson[id]
		contact := campus.Contact{
			Person:   accounts[id],
			Role:     names[l.FunctionKey],
			Main:     l.FunctionKey == mainLecturer,
			Lecturer: l.FunctionKey == mainLecturer || l.FunctionKey == lecturer,
		}
		contact.ID = id
		if claims := l.PersonClaims; claims != nil {
			contact.GivenName = claims.GivenName
			contact.Surname = claims.Surname
		}
		if contact.Role == "" {
			contact.Role = l.FunctionKey
		}
		contacts = append(contacts, contact)
	}
	return contacts, nil
}

func rank(function string) int {
	if r, ok := lectureshipRank[function]; ok {
		return r
	}
	return len(lectureshipRank)
}

// accounts returns each person's username and email, from their staff account where
// they have one: staff often also hold a student account with a different address.
// Each person is its own query: the account API takes over three seconds for any
// query with more than one person_uid, and a fifth of a second for one.
func (c *Client) accounts(ctx context.Context, personIDs []string) (map[string]campus.Person, error) {
	var mu sync.Mutex
	result := make(map[string]campus.Person, len(personIDs))
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(accountLookups)
	for _, id := range personIDs {
		g.Go(func() error {
			resp, err := c.account.UsersRestServiceGetUsersWithResponse(ctx, &account.UsersRestServiceGetUsersParams{PersonUid: &[]string{id}})
			if err != nil {
				return fmt.Errorf("search accounts: %w", err)
			}
			if err := check("search accounts", resp.HTTPResponse, resp.Body, resp.JSON200 != nil); err != nil {
				return err
			}
			for _, u := range deref(resp.JSON200.Items) {
				if picked, ok := pickAccount(deref(u.Accounts)); ok && deref(u.PersonUid) == id {
					mu.Lock()
					result[id] = picked
					mu.Unlock()
				}
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return result, nil
}

func pickAccount(accounts []account.UserAccountResource) (campus.Person, bool) {
	var picked *account.UserAccountResource
	for i, a := range accounts {
		if deref(a.Email) == "" {
			continue
		}
		if picked == nil || (deref(a.AccountTypeKey) == "STAFF" && deref(picked.AccountTypeKey) != "STAFF") {
			picked = &accounts[i]
		}
	}
	if picked == nil {
		return campus.Person{}, false
	}
	return campus.Person{Username: deref(picked.Username), Email: deref(picked.Email)}, true
}

// lectureshipFunctions caches the English names of the lectureship functions, a list
// that only changes with the CAMPUSonline configuration.
type lectureshipFunctions struct {
	mu    sync.Mutex
	byKey map[string]string
}

func (f *lectureshipFunctions) names(ctx context.Context, client *course.ClientWithResponses) (map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.byKey != nil {
		return f.byKey, nil
	}
	resp, err := client.LectureshipRestServiceGetLectureshipFunctionsWithResponse(ctx)
	if err != nil {
		return nil, fmt.Errorf("get lectureship functions: %w", err)
	}
	if err := check("get lectureship functions", resp.HTTPResponse, resp.Body, resp.JSON200 != nil); err != nil {
		return nil, err
	}
	byKey := map[string]string{}
	for _, fn := range deref(resp.JSON200.Items) {
		if fn.Name.Value != nil {
			if en := (*fn.Name.Value)["en"]; en != "" {
				byKey[fn.Key] = en
				continue
			}
		}
		byKey[fn.Key] = i18n(fn.Name.Value)
	}
	f.byKey = byKey
	return byKey, nil
}
