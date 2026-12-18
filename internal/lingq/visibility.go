package lingq

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"lingq_upload/internal/storage"
)

var (
	// ErrVisibilityChanged means the current owned inventory no longer matches the review.
	ErrVisibilityChanged = errors.New("refresh the course and review its lessons before changing visibility")
	// ErrExternalSource means an external link could not be verified for every lesson.
	ErrExternalSource = errors.New("external visibility requires linked media without a hosted upload on every lesson")
	// ErrVisibilityUncertain means a write was attempted and its result is unconfirmed.
	ErrVisibilityUncertain = errors.New("check the course on LingQ before retrying the visibility change")
)

// SetVisibility applies an explicitly approved change to one owned English
// course. The caller checks rights and approval for the exact snapshot. The
// returned status is confirmed by reading the course and every lesson back.
func SetVisibility(ctx context.Context, token string, expected storage.Batch, target string) (string, error) {
	c, err := newClient("https://www.lingq.com/api", token)
	if err != nil {
		return "", err
	}
	return c.setVisibility(ctx, expected, target)
}

func visibilityTarget(status string) bool {
	return status == "private" || status == "external" || status == "shared"
}

func (c client) setVisibility(ctx context.Context, b storage.Batch, target string) (string, error) {
	if !visibilityTarget(target) || b.AccountID <= 0 || b.Status != "complete" ||
		b.CatalogLanguage != "en" || len(b.Courses) != 1 || len(b.Lessons) == 0 {
		return "", ErrVisibilityChanged
	}
	course := b.Courses[0]
	if course.ID <= 0 || course.Language != "en" ||
		(!visibilityTarget(course.Visibility) && course.Visibility != "pending") {
		return "", ErrVisibilityChanged
	}
	ids := make([]int64, len(b.Lessons))
	seen := make(map[int64]bool)
	changed := course.Visibility != target
	for i, lesson := range b.Lessons {
		if lesson.ID <= 0 || seen[lesson.ID] || lesson.CourseID != course.ID ||
			lesson.ChapterPosition == nil || *lesson.ChapterPosition != int64(i+1) ||
			(!visibilityTarget(lesson.Visibility) && lesson.Visibility != "pending") {
			return "", ErrVisibilityChanged
		}
		ids[i], seen[lesson.ID] = lesson.ID, true
		changed = changed || lesson.Visibility != target
	}

	var profile struct{ ID int64 }
	if err := c.get(ctx, "/v2/profiles/me/", &profile); err != nil {
		return "", err
	}
	if profile.ID != b.AccountID {
		return "", ErrVisibilityChanged
	}
	path := fmt.Sprintf("/v3/en/collections/%d/", course.ID)
	if _, err := c.verifyVisibility(ctx, path, b, target, false); err != nil {
		return "", err
	}
	if !changed {
		return target, nil
	}

	// LingQ's course editor operates on the selected lesson IDs. Do not send
	// a second write, even if the first request times out or only partly applies.
	body, err := json.Marshal(struct {
		IDs    []int64 `json:"ids"`
		Status string  `json:"status"`
	}{ids, target})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+path+"lessons/", bytes.NewReader(body))
	if err != nil {
		return "", errors.New("invalid LingQ request")
	}
	req.Header.Set("Authorization", c.auth)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", ErrVisibilityUncertain
	}
	resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", ErrVisibilityUncertain
	}
	actual, err := c.verifyVisibility(ctx, path, b, target, true)
	if err != nil {
		return "", ErrVisibilityUncertain
	}
	return actual, nil
}

// A link in a course description is not evidence about its individual
// recordings. Inspect lesson-level media only, without visiting the URLs.
type visibilityLesson struct {
	item
	CanEdit             bool
	SourceURL, VideoURL string
	Audio               json.RawMessage
}

func (l visibilityLesson) externalSource() bool {
	switch string(l.Audio) {
	case "null", "false", `""`:
	default:
		// A missing field is also insufficient to rule out a hosted upload.
		return false
	}
	for _, link := range []string{l.VideoURL, l.SourceURL} {
		u, err := url.Parse(link)
		if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
			continue
		}
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		if host != "" && host != "lingq.com" && !strings.HasSuffix(host, ".lingq.com") {
			return true
		}
	}
	return false
}

// Validate the complete ordered list, including lessons filtered out of the
// analytics catalog because they belong to another account. Counters may grow.
func (c client) verifyVisibility(ctx context.Context, path string, b storage.Batch, target string, after bool) (string, error) {
	want := b.Courses[0]
	var course item
	if err := c.get(ctx, path, &course); err != nil {
		return "", err
	}
	if course.ID != want.ID || course.SharedByID != b.AccountID || course.Title != want.Title ||
		course.LessonsCount == nil || *course.LessonsCount != len(b.Lessons) ||
		(!after && (course.Status != want.Visibility || course.Date != want.RemoteDate ||
			course.Level != want.Level || !slices.Equal(course.Tags, want.Tags) ||
			catalogLabel(course.Author) != want.Author || sourceLabel(course.Source) != want.Source)) {
		return "", ErrVisibilityChanged
	}
	actual := target
	confirmed := func(status string) bool {
		if target == "shared" && status == "pending" {
			actual = "pending"
			return true
		}
		return status == target
	}
	if after && !confirmed(course.Status) {
		return "", ErrVisibilityChanged
	}
	i := 0
	for page := 1; ; page++ {
		var p struct {
			Count   int
			Next    string
			Results []visibilityLesson
		}
		if err := c.get(ctx, fmt.Sprintf("%slessons/?page=%d&page_size=100", path, page), &p); err != nil {
			return "", err
		}
		if p.Count != len(b.Lessons) || len(p.Results) == 0 || len(p.Results) > p.Count-i {
			return "", ErrVisibilityChanged
		}
		for _, l := range p.Results {
			expected := b.Lessons[i]
			if l.ID != expected.ID || l.CollectionID != want.ID || l.SharedByID != b.AccountID || !l.CanEdit ||
				l.Title != expected.Title || !equalDuration(l.Duration, expected.DurationSeconds) ||
				(!after && (l.Status != expected.Visibility || l.Date != expected.RemoteDate)) ||
				(after && !confirmed(l.Status)) {
				return "", ErrVisibilityChanged
			}
			if target == "external" && !l.externalSource() {
				return "", ErrExternalSource
			}
			i++
		}
		if (p.Next != "") != (i < p.Count) {
			return "", ErrVisibilityChanged
		}
		if i == p.Count {
			return actual, nil
		}
	}
}

func equalDuration(a, b *int64) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
