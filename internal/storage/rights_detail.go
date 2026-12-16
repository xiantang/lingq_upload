package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// RightsDetail is for the private course review page only. Do not serialize
// evidence or the identities of reviewers through the general dashboard API.
type RightsDetail struct {
	Course            RightsCourse  `json:"-"`
	Sync              CatalogSync   `json:"-"`
	History           []RightsEvent `json:"-"`
	TerritoryMismatch bool          `json:"-"`
}

// RightsEvent contains the decision as recorded, before any later catalog
// changes. RecordedAt is empty when the original import time is unknown.
type RightsEvent struct {
	RightsAsset
	RecordedAt string `json:"recorded_at"`
}

// RightsDetail reads one current English course, even if it has since become
// private. Scope, evidence and history share a single account and snapshot.
// An unknown course returns nil. History is newest first.
func (db *Store) RightsDetail(ctx context.Context, courseID int64) (*RightsDetail, error) {
	const query = dashboardSync + rightsCatalog + `
SELECT json_object(` + syncFields + `,
    'course', ` + rightsCourseJSON + `,
    'history', (SELECT json_group_array(json_set(review, '$.recorded_at', recorded_at))
                FROM (SELECT review, recorded_at FROM rights_history h
                      WHERE h.account_id = c.account_id AND h.course_id = c.course_id
                      ORDER BY h.event_id DESC))
) FROM reviewable c WHERE c.course_id = %d;`
	raw, err := db.run(ctx, fmt.Sprintf(query, courseID))
	if err != nil {
		return nil, fmt.Errorf("read private rights detail: %w", err)
	}
	if raw == "" {
		return nil, nil
	}
	var snapshot struct {
		CatalogSync
		Course  RightsCourse
		History []RightsEvent
	}
	if json.Unmarshal([]byte(raw), &snapshot) != nil {
		return nil, errors.New("invalid private rights detail")
	}
	c := &snapshot.Course
	if err := c.summarize(); err != nil {
		return nil, err
	}
	for i := range c.Assets {
		a := &c.Assets[i]
		a.Missing = a.requirements()
	}
	return &RightsDetail{
		Course: *c, Sync: snapshot.CatalogSync, History: snapshot.History,
		TerritoryMismatch: c.territoryMismatch,
	}, nil
}

// Attribution is informational because requirements vary by license.
func (a RightsAsset) missingFields() []string {
	var missing []string
	if strings.TrimSpace(a.Source) == "" {
		missing = append(missing, "source")
	}
	if strings.TrimSpace(a.Evidence) == "" {
		missing = append(missing, "evidence")
	}
	if len(a.Territories) == 0 {
		missing = append(missing, "territories")
	}
	if strings.TrimSpace(a.Reviewer) == "" {
		missing = append(missing, "reviewer")
	}
	if a.ReviewDate == "" {
		missing = append(missing, "review_date")
	}
	return missing
}

func (a RightsAsset) requirements() []string {
	missing := a.missingFields()
	switch {
	case a.Stale:
		missing = append(missing, "stale")
	case a.Decision == "restricted":
		missing = append(missing, "restricted")
	case a.Decision == "unverified":
		missing = append(missing, "decision")
	}
	return missing
}
