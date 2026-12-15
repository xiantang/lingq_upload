// Package lingq reads the authenticated account's LingQ catalog.
package lingq

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"lingq_upload/internal/storage"
)

var languageCode = regexp.MustCompile(`^[a-z]{2,3}([-_][a-zA-Z]{2,4})?$`)

type client struct {
	base, auth string
	http       *http.Client
}

// FetchCatalog reads the account's courses and lessons without modifying LingQ.
// The caller supplies sync metadata before importing the returned batch. On
// failure only the account ID is returned, if known, for logging the failed run.
func FetchCatalog(ctx context.Context, token, language string) (storage.Batch, error) {
	return fetchCatalog(ctx, "https://www.lingq.com/api", token, language)
}

func fetchCatalog(ctx context.Context, base, token, language string) (storage.Batch, error) {
	var batch storage.Batch
	if !languageCode.MatchString(language) {
		return batch, fmt.Errorf("invalid LingQ language code")
	}
	c, err := newClient(base, token)
	if err != nil {
		return batch, err
	}
	var profile struct{ ID int64 }
	if err := c.get(ctx, "/v2/profiles/me/", &profile); err != nil {
		return batch, fmt.Errorf("read LingQ profile: %w", err)
	}
	if profile.ID <= 0 {
		return batch, fmt.Errorf("missing LingQ profile ID")
	}
	batch.AccountID = profile.ID
	if err := c.catalog(ctx, language, &batch); err != nil {
		return storage.Batch{AccountID: profile.ID}, err
	}
	return batch, nil
}

func newClient(base, token string) (client, error) {
	token = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(token), "Token "))
	if token == "" || token == "Token" || strings.ContainsAny(token, " \t\r\n") {
		return client{}, fmt.Errorf("invalid or missing LingQ API key")
	}
	return client{base, "Token " + token, &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// The /my/ list can include followed courses. Ownership comes from the
// individual course detail, not its presence in that list or its title.
func (c client) catalog(ctx context.Context, language string, batch *storage.Batch) error {
	root := "/v3/" + language + "/collections/"
	courses, err := c.list(ctx, root+"my/")
	if err != nil {
		return fmt.Errorf("list LingQ courses: %w", err)
	}
	seen := make(map[int64]bool)
	for _, summary := range courses {
		path := fmt.Sprintf("%s%d/", root, summary.ID)
		var course item
		if err := c.get(ctx, path, &course); err != nil {
			return fmt.Errorf("read course %d: %w", summary.ID, err)
		}
		if course.ID != summary.ID || course.SharedByID <= 0 {
			return fmt.Errorf("cannot verify ownership of course %d", summary.ID)
		}
		if course.SharedByID != batch.AccountID {
			continue
		}
		batch.Courses = append(batch.Courses, storage.Course{
			ID: course.ID, Language: language, Title: course.Title, Level: course.Level,
			Visibility: course.Status, RemoteDate: course.Date, Tags: course.Tags,
			Author: catalogLabel(course.Author), Source: sourceLabel(course.Source),
		})
		if course.LessonsCount != nil && *course.LessonsCount == 0 {
			continue
		}
		lessons, err := c.list(ctx, path+"lessons/")
		if err != nil {
			return fmt.Errorf("list lessons for course %d: %w", course.ID, err)
		}
		if course.LessonsCount != nil && *course.LessonsCount != len(lessons) {
			return fmt.Errorf("lesson count changed for course %d", course.ID)
		}
		start := len(batch.Lessons)
		for i, l := range lessons {
			if l.CollectionID != course.ID || seen[l.ID] || (l.ViewsCount != nil && *l.ViewsCount < 0) || (l.Duration != nil && *l.Duration < 0) {
				return fmt.Errorf("inconsistent lesson data for course %d", course.ID)
			}
			seen[l.ID] = true
			if l.SharedByID != 0 && l.SharedByID != batch.AccountID {
				continue
			}
			// Keep the original catalog position, including gaps for other owners.
			position := int64(i + 1)
			batch.Lessons = append(batch.Lessons, storage.Lesson{
				ChapterPosition: &position,
				ID:              l.ID, CourseID: course.ID, Title: l.Title, Visibility: l.Status,
				Views: l.ViewsCount, RemoteDate: l.Date, DurationSeconds: l.Duration,
			})
		}
		// A filtered tail would make the last owned lesson look like the
		// final chapter. Mark its position unknown to suppress that ratio.
		if n := len(batch.Lessons); n > start && batch.Lessons[n-1].ID != lessons[len(lessons)-1].ID {
			batch.Lessons[n-1].ChapterPosition = nil
		}
	}
	return nil
}

type item struct {
	ID, SharedByID, CollectionID int64
	Title, Level, Status, Date   string
	LessonsCount                 *int
	ViewsCount                   *int64
	Tags                         []string
	Duration                     *int64
	Author, Source               json.RawMessage
}

// catalogLabel accepts optional display names only. Never copy the source
// object (which can contain private URLs) into the dashboard database.
func catalogLabel(raw json.RawMessage) string {
	var name string
	if json.Unmarshal(raw, &name) != nil {
		var named struct{ Name string }
		if json.Unmarshal(raw, &named) != nil {
			return ""
		}
		name = named.Name
	}
	name = strings.TrimSpace(name)
	if len(name) > 256 || strings.ContainsAny(name, "\r\n\x00") || strings.Contains(name, "://") {
		return ""
	}
	return name
}

func sourceLabel(raw json.RawMessage) string {
	label := catalogLabel(raw)
	switch strings.ToLower(label) {
	case "english-e-reader", "english-e-reader.net":
		return "English-e-reader"
	case "youtube":
		return "YouTube"
	}
	return label
}

func (c client) list(ctx context.Context, path string) ([]item, error) {
	var items []item
	seen := make(map[int64]bool)
	total := -1
	for page := 1; ; page++ {
		var p struct {
			Count   *int
			Next    string
			Results []item
		}
		// Never forward credentials to a server-provided next URL.
		if err := c.get(ctx, fmt.Sprintf("%s?page=%d&page_size=100", path, page), &p); err != nil {
			return nil, fmt.Errorf("page %d: %w", page, err)
		}
		if p.Count == nil || p.Results == nil || (page > 1 && total != *p.Count) {
			return nil, fmt.Errorf("missing or inconsistent page metadata")
		}
		total = *p.Count
		for _, x := range p.Results {
			if x.ID <= 0 || seen[x.ID] {
				return nil, fmt.Errorf("missing or duplicate ID on page %d", page)
			}
			seen[x.ID] = true
			items = append(items, x)
		}
		if len(items) == total && p.Next == "" {
			return items, nil
		}
		if len(p.Results) == 0 || len(items) >= total || p.Next == "" {
			return nil, fmt.Errorf("incomplete pagination on page %d", page)
		}
	}
}

func (c client) get(ctx context.Context, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+path, nil)
	if err != nil {
		return fmt.Errorf("invalid LingQ request")
	}
	req.Header.Set("Authorization", c.auth)
	for attempt := 0; ; attempt++ {
		resp, err := c.http.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("LingQ request failed")
		}
		if resp.StatusCode == http.StatusOK {
			defer resp.Body.Close()
			// Neither the response body nor raw decoding errors belong in logs.
			dec := json.NewDecoder(resp.Body)
			if dec.Decode(dst) != nil || dec.Decode(new(any)) != io.EOF {
				return fmt.Errorf("invalid LingQ response")
			}
			return nil
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusTooManyRequests || attempt >= 2 {
			return fmt.Errorf("LingQ HTTP %d", resp.StatusCode)
		}
		delay := time.Second << attempt
		header := resp.Header.Get("Retry-After")
		if seconds, err := strconv.ParseUint(header, 10, 32); err == nil {
			delay = time.Duration(seconds) * time.Second
		} else if when, err := http.ParseTime(header); err == nil {
			delay = time.Until(when)
		}
		if delay > time.Minute {
			return fmt.Errorf("LingQ HTTP 429: retry later")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}
