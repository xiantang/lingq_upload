package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
)

// CatalogSync identifies the snapshot and the last recorded sync attempt.
type CatalogSync struct {
	ObservedAt     string `json:"observed_at"`
	LastSyncAt     string `json:"last_sync_at"`
	LastSyncStatus string `json:"last_sync_status"`
}

// RightsReport inventories the latest complete English catalog for private review.
type RightsReport struct {
	runID             string
	Sync              CatalogSync    `json:"-"`
	AccountID         int64          `json:"account_id"`
	AsOf              string         `json:"as_of"`
	TotalAssets       int            `json:"total_assets"`
	ReviewedAssets    int            `json:"reviewed_assets"`
	ClearedCourses    int            `json:"cleared_courses"`
	PendingCourses    int            `json:"pending_courses"`
	RestrictedCourses int            `json:"restricted_courses"`
	Courses           []RightsCourse `json:"courses"`
}

// RightsCourse combines catalog metadata and the decisions for all five assets.
type RightsCourse struct {
	ID                int64         `json:"id"`
	Scope             string        `json:"scope"`
	Title             string        `json:"title"`
	Visibility        string        `json:"visibility"`
	SharedLessons     int           `json:"shared_lessons"`
	ReviewedAssets    int           `json:"reviewed_assets"`
	Decision          string        `json:"decision"`
	Remediation       string        `json:"remediation"`
	Assets            []RightsAsset `json:"assets"`
	HasAudio          bool          `json:"-"` // Positive evidence from Publication, never supplied by a review.
	HasCover          bool          `json:"-"`
	territoryMismatch bool
	rawScope          string
}

// RightsAsset contains private evidence for one version of one course asset.
type RightsAsset struct {
	Asset       string   `json:"asset"`
	Source      string   `json:"source"`
	Evidence    string   `json:"evidence"`
	Attribution string   `json:"attribution,omitempty"`
	Territories []string `json:"territories"`
	Decision    string   `json:"decision"`
	Reviewer    string   `json:"reviewer"`
	ReviewDate  string   `json:"review_date"`
	Revision    string   `json:"revision,omitempty"`
	Stale       bool     `json:"-"`
	Missing     []string `json:"-"`
}

var rightsAssets = []string{"text", "edition", "translation", "audio", "cover"}

const rightsReviewable = `,
shared AS (
    SELECT course_id, count(*) AS shared_lessons FROM current_lessons
    WHERE visibility='shared' GROUP BY course_id
), reviewable AS (
    SELECT account_id, run_id, course_id, title, visibility, remote_date, coalesce(shared_lessons,0) AS shared_lessons
    FROM current_courses LEFT JOIN shared USING(course_id)
)`

const rightsCatalog = rightsReviewable + `, eligible AS (
    SELECT * FROM reviewable
    WHERE visibility='shared' OR shared_lessons>0
)`

// A review before sharing is always scoped to one explicit course. Use the
// same selection when reading the export and checking it under the write lock.
func rightsCatalogFor(courseID int64) string {
	if courseID == 0 {
		return rightsCatalog
	}
	return rightsReviewable + fmt.Sprintf(`, eligible AS (
    SELECT * FROM reviewable WHERE course_id=%d
)`, courseID)
}

// The ordered JSON inventory is a string here, then replaced by its hash.
// Include private lessons and recorded fingerprints, excluding popularity
// counters and file paths. The empty suffix preserves pre-history scopes.
const rightsScope = `json_array(c.account_id,c.course_id,c.title,c.visibility,c.remote_date,(
            SELECT json_group_array(json_array(lesson_id,title,visibility,remote_date,duration_seconds,chapter_position))
            FROM (SELECT * FROM lesson_observations l
                  WHERE l.account_id=c.account_id AND l.run_id=c.run_id AND l.course_id=c.course_id
                  ORDER BY lesson_id)
        )) || (
            SELECT CASE WHEN count(*)=0 THEN '' ELSE json_group_array(json_array(attempt_id,position,kind,sha256)) END
            FROM (SELECT attempt_id,position,kind,sha256
                  FROM upload_attempts u JOIN upload_materials USING(account_id,attempt_id)
                  WHERE u.account_id=c.account_id AND u.course_id=c.course_id AND u.language='en'
                  ORDER BY attempt_id,position,kind)
        )`

const rightsCourseJSON = `json_object(
        'id', course_id, 'title', title, 'visibility', visibility, 'shared_lessons', shared_lessons,
        'scope', ` + rightsScope + `,
        'assets', (SELECT json_group_array(json(review)) FROM rights_reviews r
                   WHERE r.account_id=c.account_id AND r.course_id=c.course_id)
    )`

const rightsInventory = `(SELECT json_group_array(` + rightsCourseJSON + `)
    FROM (SELECT * FROM eligible ORDER BY title,course_id) c)`

// Rights reports review coverage. Neither a source name nor visibility confers clearance.
func (db *Store) Rights(ctx context.Context) (RightsReport, error) {
	return db.rights(ctx, 0)
}

// RightsForCourse exports one current English course for review, including
// private and external courses outside the usual shared inventory.
func (db *Store) RightsForCourse(ctx context.Context, courseID int64) (RightsReport, error) {
	if courseID < 1 {
		return RightsReport{}, errors.New("expected a positive course ID")
	}
	return db.rights(ctx, courseID)
}

func (db *Store) rights(ctx context.Context, courseID int64) (RightsReport, error) {
	var snapshot struct {
		RightsReport
		Run string `json:"run_id"`
		CatalogSync
	}
	raw, err := db.run(ctx, dashboardSync+rightsCatalogFor(courseID)+`
SELECT json_object(`+syncFields+`,
    'run_id', (SELECT run_id FROM latest),
    'account_id', (SELECT account_id FROM latest),
    'as_of', (SELECT observation_day FROM latest),
    'courses', `+rightsInventory+`
);`)
	if err != nil {
		return RightsReport{}, fmt.Errorf("read rights inventory: %w", err)
	}
	if json.Unmarshal([]byte(raw), &snapshot) != nil {
		return RightsReport{}, errors.New("invalid rights inventory")
	}
	report := snapshot.RightsReport
	if courseID != 0 && len(report.Courses) != 1 {
		return RightsReport{}, errors.New("course missing from current English catalog")
	}
	report.runID = snapshot.Run
	report.Sync = snapshot.CatalogSync
	if err := report.summarize(); err != nil {
		return RightsReport{}, err
	}
	return report, nil
}

func (report *RightsReport) summarize() error {
	for i := range report.Courses {
		c := &report.Courses[i]
		if err := c.summarize(); err != nil {
			return fmt.Errorf("course %d: %w", c.ID, err)
		}
		report.TotalAssets += len(c.Assets)
		report.ReviewedAssets += c.ReviewedAssets
		switch c.Decision {
		case "restricted":
			report.RestrictedCourses++
		case "cleared":
			report.ClearedCourses++
		default:
			report.PendingCourses++
		}
	}
	return nil
}

// A reviewed revision covers the content observed at review time. An initial
// source note carries no permission and can be recorded without an export.
func (a RightsAsset) revision(scope string) (string, error) {
	a.Revision = ""
	if a.Decision == "unverified" {
		scope = ""
	}
	encoded, err := json.Marshal(a)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte(scope), encoded...))), nil
}

func (a *RightsAsset) validate() error {
	if !slices.Contains(rightsAssets, a.Asset) {
		return errors.New("unknown rights asset")
	}
	if a.Decision == "" {
		a.Decision = "unverified"
	}
	if a.Territories == nil {
		a.Territories = []string{}
	}
	for i, territory := range a.Territories {
		name := strings.TrimSpace(territory)
		if name == "" || slices.Contains(a.Territories[:i], name) {
			return errors.New("territories must be distinct and nonempty")
		}
		a.Territories[i] = name
	}
	slices.Sort(a.Territories)
	if a.ReviewDate != "" {
		if _, err := time.Parse(time.DateOnly, a.ReviewDate); err != nil {
			return errors.New("expected review_date in YYYY-MM-DD format")
		}
	}
	switch a.Decision {
	case "unverified":
		return nil
	case "not_applicable":
		if a.Asset == "text" {
			return errors.New("text requires review")
		}
	case "cleared", "restricted":
	default:
		return errors.New("unknown rights decision")
	}
	if len(a.missingFields()) > 0 {
		return errors.New("review requires source, evidence, territories, reviewer and review_date")
	}
	return nil
}

func (c *RightsCourse) summarize() error {
	c.rawScope = c.Scope
	c.Scope = fmt.Sprintf("%x", sha256.Sum256([]byte(c.Scope)))
	saved := make(map[string]RightsAsset)
	stale := false
	for _, a := range c.Assets {
		if err := a.validate(); err != nil {
			return err
		}
		if a.Decision != "unverified" {
			expected, err := a.revision(c.Scope)
			if err != nil {
				return err
			}
			if a.Revision != expected {
				a.Decision = "unverified"
				a.Stale = true
				stale = true
			}
		}
		saved[a.Asset] = a
	}
	c.Assets = nil
	var territories []string
	var restricted bool
	for _, name := range rightsAssets {
		a, found := saved[name]
		if !found {
			a = RightsAsset{Asset: name, Decision: "unverified", Territories: []string{}}
		}
		c.Assets = append(c.Assets, a)
		if a.Decision == "unverified" {
			continue
		}
		c.ReviewedAssets++
		restricted = restricted || a.Decision == "restricted"
		if territories == nil {
			territories = a.Territories
		}
		c.territoryMismatch = c.territoryMismatch || !slices.Equal(territories, a.Territories)
	}
	switch {
	case restricted:
		c.Decision, c.Remediation = "restricted", "Pause sharing and replace or license restricted assets."
	case stale:
		c.Decision, c.Remediation = "unverified", "Pause sharing and review permissions against the current catalog."
	case c.ReviewedAssets < len(c.Assets):
		c.Decision, c.Remediation = "unverified", "Pause sharing and verify missing permissions."
	case c.territoryMismatch:
		c.Decision, c.Remediation = "unverified", "Pause sharing and reconcile the distribution territories."
	default:
		c.Decision, c.Remediation = "cleared", "Retain evidence and review again if assets or territories change."
	}
	return nil
}

// ImportRights applies an owner-reviewed JSON file atomically. Missing courses
// and assets are preserved. Catalog metadata and summary counts are ignored.
func (db *Store) ImportRights(ctx context.Context, data []byte) error {
	return db.importRights(ctx, data, 0)
}

// ImportCourseRights applies only a review exported for this exact course.
// The scope is mandatory even for an initial unverified note.
func (db *Store) ImportCourseRights(ctx context.Context, courseID int64, data []byte) error {
	if courseID < 1 {
		return errors.New("expected a positive course ID")
	}
	return db.importRights(ctx, data, courseID)
}

func (db *Store) importRights(ctx context.Context, data []byte, courseID int64) error {
	var doc RightsReport
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&doc) != nil || decoder.Decode(new(any)) != io.EOF ||
		doc.AccountID <= 0 || len(doc.Courses) == 0 {
		return errors.New("expected a rights document with account_id and courses")
	}
	if courseID != 0 && (len(doc.Courses) != 1 || doc.Courses[0].ID != courseID || doc.Courses[0].Scope == "") {
		return errors.New("expected one review with the requested course ID and exported scope")
	}
	current, err := db.rights(ctx, courseID)
	if err != nil {
		return err
	}
	inventory := make(map[int64]*RightsCourse, len(current.Courses))
	for i := range current.Courses {
		c := &current.Courses[i]
		inventory[c.ID] = c
	}
	type edit struct {
		CourseID int64       `json:"course_id"`
		Scope    string      `json:"scope"`
		Previous string      `json:"previous"`
		Review   RightsAsset `json:"review"`
	}
	var edits []edit
	seen := make(map[int64]bool)
	for _, c := range doc.Courses {
		if c.ID <= 0 || seen[c.ID] || len(c.Assets) == 0 {
			return errors.New("each course needs a unique positive ID and assets")
		}
		seen[c.ID] = true
		entry := inventory[c.ID]
		if entry == nil || (c.Scope != "" && c.Scope != entry.Scope) {
			return fmt.Errorf("course %d: stale scope, export the current inventory", c.ID)
		}
		assets := make(map[string]bool)
		for _, a := range c.Assets {
			if err := a.validate(); err != nil {
				return fmt.Errorf("course %d: %w", c.ID, err)
			}
			if assets[a.Asset] {
				return fmt.Errorf("course %d: duplicate asset %s", c.ID, a.Asset)
			}
			assets[a.Asset] = true
			previous := a.Revision
			if a.Decision != "unverified" && c.Scope == "" {
				return fmt.Errorf("course %d: review requires the exported scope", c.ID)
			}
			a.Revision, err = a.revision(c.Scope)
			if err != nil {
				return err
			}
			edits = append(edits, edit{c.ID, entry.rawScope, previous, a})
		}
	}
	payload, err := json.Marshal(edits)
	if err != nil {
		return err
	}
	// Check scope and revisions under the same write lock. An exact replay
	// succeeds. A single unmatched edit aborts the entire transaction.
	query := `BEGIN IMMEDIATE;
CREATE TEMP TABLE applied (n INTEGER CONSTRAINT stale_or_unknown_rights_review CHECK(n=%d));
` + strings.TrimPrefix(dashboardCatalog, "PRAGMA query_only=ON;") + rightsCatalogFor(courseID) + `
INSERT INTO rights_reviews(account_id, course_id, asset, review)
SELECT c.account_id,c.course_id,j.value->>'$.review.asset',j.value->'$.review'
FROM json_each(CAST(X'%x' AS TEXT)) j
JOIN eligible c ON c.account_id=%d AND c.run_id=CAST(X'%x' AS TEXT) AND c.course_id=j.value->>'$.course_id'
               AND (` + rightsScope + `)=j.value->>'$.scope'
LEFT JOIN rights_reviews r ON r.account_id=c.account_id AND r.course_id=c.course_id
                         AND r.asset=j.value->>'$.review.asset'
WHERE (r.asset IS NULL AND j.value->>'$.previous'='')
   OR r.review->>'$.revision' IN (j.value->>'$.previous', j.value->>'$.review.revision')
ON CONFLICT(account_id,course_id,asset) DO UPDATE SET review=excluded.review;
INSERT INTO applied VALUES(changes());
COMMIT;`
	_, err = db.run(ctx, fmt.Sprintf(query, len(edits), payload, doc.AccountID, current.runID))
	if err != nil {
		return fmt.Errorf("import rights (check account, course IDs and current revisions): %w", err)
	}
	return nil
}
