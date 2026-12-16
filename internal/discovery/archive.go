package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"lingq_upload/internal/candidate"
)

const archiveSummary = "https://be-api.us.archive.org/views/v1/short/"

// Archive refreshes item views for one LibriVox recording. Import the result
// as a new observation. Missing data never inherits the previous counts.
func Archive(ctx context.Context, client *http.Client, entry Entry, now time.Time) (Entry, error) {
	if err := ctx.Err(); err != nil {
		return Entry{}, err
	}
	if entry.Source != "librivox" || entry.RecordingID == "" || entry.EditionID != "" ||
		entry.Validate() != nil || entry.Document.Candidate.Recording == nil || !now.After(entry.RetrievedAt) {
		return Entry{}, errors.New("Archive requires a LibriVox recording and a newer retrieval time")
	}

	// Copy only the fields that change, keeping the caller's snapshot intact.
	c := *entry.Document.Candidate
	ids := candidate.SourceIDs{}
	if c.SourceIDs != nil {
		ids = *c.SourceIDs
	}
	if ids.LibriVox != "" && entry.RecordingID != "librivox:"+ids.LibriVox {
		return Entry{}, errors.New("conflicting LibriVox recording identifier")
	}
	id := ids.InternetArchive
	if id != "" && lvArchiveID("https://archive.org/details/"+id) != id {
		return Entry{}, errors.New("invalid Internet Archive identifier")
	}
	warning := ""
	for _, ch := range c.Recording.Chapters {
		track := lvArchiveID(lvURL(ch.MP3URL))
		if track == "" {
			continue
		}
		if id != "" && id != track {
			warning = "archive_conflicting_ids"
			break
		}
		id = track
	}

	if id == "" {
		warning = "archive_missing_id"
	}
	var views archiveViews
	if warning == "" {
		var err error
		views, warning, err = fetchViews(ctx, client, id)
		if err != nil {
			return Entry{}, err
		}
		ids.InternetArchive = id
		c.SourceIDs = &ids
	}
	if entry.CatalogRetrievedAt == nil {
		catalog := entry.RetrievedAt.UTC()
		entry.CatalogRetrievedAt = &catalog
	}
	entry.RetrievedAt = now.UTC()
	entry.Warnings = slices.DeleteFunc(slices.Clone(entry.Warnings), func(w string) bool {
		return strings.HasPrefix(w, "archive_")
	})
	if warning != "" {
		entry.Warnings = append(entry.Warnings, warning)
	}
	c.Popularity = slices.DeleteFunc(slices.Clone(c.Popularity), func(m candidate.Observation) bool {
		return m.Source == "internet_archive"
	})
	date := entry.RetrievedAt.Format(time.DateOnly)
	month, week := 30, 7
	c.Popularity = append(c.Popularity,
		candidate.Observation{Source: "internet_archive", Metric: "views", WindowDays: &month, ObservedOn: date, Value: views.Month},
		candidate.Observation{Source: "internet_archive", Metric: "views", WindowDays: &week, ObservedOn: date, Value: views.Week},
		candidate.Observation{Source: "internet_archive", Metric: "views_all_time", ObservedOn: date, Value: views.AllTime},
	)
	entry.Document.Candidate = &c
	if err := entry.Validate(); err != nil {
		return Entry{}, fmt.Errorf("invalid Archive observation: %w", err)
	}
	return entry, nil
}

type archiveViews struct {
	HaveData *bool  `json:"have_data"`
	Month    *int64 `json:"last_30day"`
	Week     *int64 `json:"last_7day"`
	AllTime  *int64 `json:"all_time"`
}

func fetchViews(ctx context.Context, client *http.Client, id string) (archiveViews, string, error) {
	body, status, err := fetch(ctx, client, archiveSummary+id)
	if err != nil {
		return archiveViews{}, "", fmt.Errorf("Archive views: %w", err)
	}
	if status == http.StatusNotFound {
		return archiveViews{}, "archive_not_found", nil
	}
	if status != http.StatusOK {
		return archiveViews{}, "", fmt.Errorf("Archive views returned HTTP %d", status)
	}
	var response map[string]archiveViews
	if json.Unmarshal(body, &response) != nil || response[id].HaveData == nil {
		return archiveViews{}, "", errors.New("invalid Archive views response for requested identifier")
	}
	views := response[id]
	if !*views.HaveData {
		// The API returns placeholder zeros when this flag is false.
		return archiveViews{}, "archive_no_data", nil
	}
	if views.Month == nil || views.Week == nil || views.AllTime == nil {
		return views, "archive_partial_data", nil
	}
	return views, "", nil
}
