package storage

import (
	"context"
	"sort"
	"strings"
	"time"
)

// PerformanceReport compares currently shared lessons in the same observation window.
// Days is zero for the separate cumulative counter view. Shares are percentages.
type PerformanceReport struct {
	Days        int                `json:"days"`
	AsOf        string             `json:"as_of"`
	Total       PerformanceGroup   `json:"total"`
	Sources     []PerformanceGroup `json:"sources"`
	Levels      []PerformanceGroup `json:"levels"`
	Genres      []PerformanceGroup `json:"genres"`
	LevelGenres []PerformanceGroup `json:"level_genres"`
	Cohorts     []PerformanceGroup `json:"cohorts"`
	TopCourses  []PerformanceGroup `json:"top_courses"`
	TopTenShare *float64           `json:"top_ten_share"`
}

// PerformanceGroup counts all courses and lessons represented in a group.
// Only eligible lessons contribute to the numerator and denominator of its average.
type PerformanceGroup struct {
	Name            string   `json:"name"`
	CourseID        int64    `json:"course_id,omitempty"`
	Courses         int      `json:"courses"`
	Lessons         int      `json:"lessons"`
	EligibleLessons int      `json:"eligible_lessons"`
	Views           *int64   `json:"views"`
	Share           *float64 `json:"share"`
	ViewsPerLesson  *float64 `json:"views_per_lesson"`
}

// Performance uses Trending's lesson eligibility rules and a single snapshot of the catalog.
func (db *Store) Performance(ctx context.Context, days int) (PerformanceReport, error) {
	trends, err := db.Trending(ctx, days)
	if err != nil {
		return PerformanceReport{}, err
	}
	return summarizePerformance(trends), nil
}

func (g *PerformanceGroup) add(lessons, eligible int, views *int64) {
	g.Lessons += lessons
	g.EligibleLessons += eligible
	if views != nil {
		if g.Views == nil {
			g.Views = new(int64)
		}
		*g.Views += *views
	}
}

func (g *PerformanceGroup) finish(total *int64) {
	if g.Views == nil {
		return
	}
	mean := float64(*g.Views) / float64(g.EligibleLessons)
	g.ViewsPerLesson = &mean
	if total != nil && *total > 0 {
		pct := 100 * float64(*g.Views) / float64(*total)
		g.Share = &pct
	}
}

type breakdown map[string]*PerformanceGroup

func (groups breakdown) addCourse(label string, c *PerformanceGroup) {
	if groups[label] == nil {
		groups[label] = &PerformanceGroup{Name: label}
	}
	g := groups[label]
	g.Courses++
	g.add(c.Lessons, c.EligibleLessons, c.Views)
}

func rankGroups(groups []PerformanceGroup) {
	sort.Slice(groups, func(i, j int) bool {
		a, b := groups[i], groups[j]
		if (a.Views == nil) != (b.Views == nil) {
			return a.Views != nil
		}
		if a.Views != nil && *a.Views != *b.Views {
			return *a.Views > *b.Views
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.CourseID < b.CourseID
	})
}

func (groups breakdown) rows(total *int64) []PerformanceGroup {
	rows := make([]PerformanceGroup, 0, len(groups))
	for _, g := range groups {
		g.finish(total)
		rows = append(rows, *g)
	}
	rankGroups(rows)
	return rows
}

func summarizePerformance(t TrendReport) PerformanceReport {
	r := PerformanceReport{Days: t.Days, AsOf: t.AsOf, Total: PerformanceGroup{Name: "Total"}}
	// Group lesson rows ourselves so a missing sibling never erases a measured lesson.
	type course struct {
		PerformanceGroup
		level, genre, cohort string
	}
	byID := make(map[int64]*course)
	for _, lesson := range t.Lessons {
		c := byID[lesson.CourseID]
		if c == nil {
			level := strings.TrimSpace(lesson.Level)
			if level == "" {
				level = "Unknown"
			}
			c = &course{
				PerformanceGroup: PerformanceGroup{Name: lesson.CourseTitle, CourseID: lesson.CourseID, Courses: 1},
				level:            level,
				genre:            courseGenre(lesson.Tags),
				cohort:           courseCohort(lesson.RemoteDate, t.AsOf, t.Days),
			}
			byID[lesson.CourseID] = c
		}
		if lesson.Views == nil {
			c.Lessons++
		} else {
			c.add(1, 1, lesson.Views)
		}
	}
	sources, levels, genres, pairs, cohorts := breakdown{}, breakdown{}, breakdown{}, breakdown{}, breakdown{}
	for _, c := range byID {
		r.Total.Courses++
		r.Total.add(c.Lessons, c.EligibleLessons, c.Views)
		sources.addCourse(courseSource(c.Name), &c.PerformanceGroup)
		levels.addCourse(c.level, &c.PerformanceGroup)
		genres.addCourse(c.genre, &c.PerformanceGroup)
		pairs.addCourse(c.level+" × "+c.genre, &c.PerformanceGroup)
		cohorts.addCourse(c.cohort, &c.PerformanceGroup)
	}
	total := r.Total.Views
	r.Total.finish(total)
	r.Sources, r.Levels, r.Genres = sources.rows(total), levels.rows(total), genres.rows(total)
	r.LevelGenres, r.Cohorts = pairs.rows(total), cohorts.rows(total)
	r.TopCourses = make([]PerformanceGroup, 0, len(byID))
	for _, c := range byID {
		if c.Views != nil {
			c.finish(total)
			r.TopCourses = append(r.TopCourses, c.PerformanceGroup)
		}
	}
	rankGroups(r.TopCourses)
	r.TopCourses = r.TopCourses[:min(10, len(r.TopCourses))]
	if total != nil && *total > 0 {
		var top int64
		for _, c := range r.TopCourses {
			top += *c.Views
		}
		pct := 100 * float64(top) / float64(*total)
		r.TopTenShare = &pct
	}
	return r
}

func courseSource(title string) string {
	name := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(title)), "’", "'")
	switch {
	case strings.Contains(name, "english-e-reader"):
		return "English-e-reader"
	case strings.HasPrefix(name, "luke's english podcast"):
		return "Luke's English Podcast"
	case strings.HasPrefix(name, "reallife english"):
		return "RealLife English"
	case strings.HasPrefix(name, "english like a native"):
		return "English Like A Native"
	default:
		return "Unknown"
	}
}

// Only explicit genre tags count. An adaptation flag or topic does not identify a genre.
var genreTags = map[string]string{
	"adventure": "Adventure", "biography": "Biography", "autobiography": "Autobiography",
	"comedy": "Comedy", "crime": "Crime", "detective": "Detective", "drama": "Drama",
	"fable": "Fable", "fables": "Fable", "fairy tale": "Fairy tale", "fairy tales": "Fairy tale",
	"fantasy": "Fantasy", "historical fiction": "Historical fiction", "horror": "Horror",
	"life story": "Life story", "mystery": "Mystery", "poetry": "Poetry", "romance": "Romance",
	"science fiction": "Science fiction", "sci fi": "Science fiction", "thriller": "Thriller",
}

func courseGenre(tags []string) string {
	genre := ""
	for _, tag := range tags {
		key := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(tag, "-", " ")))
		if label := genreTags[key]; label != "" {
			if genre != "" && genre != label {
				return "Multiple"
			}
			genre = label
		}
	}
	if genre == "" {
		return "Unknown"
	}
	return genre
}

func courseCohort(date, asOf string, days int) string {
	end, err := time.Parse(time.DateOnly, asOf)
	if err != nil {
		return "Unknown"
	}
	created, err := time.Parse(time.DateOnly, date)
	if err != nil || created.After(end) {
		return "Unknown"
	}
	// Freeze the age boundary at the baseline so aging mid-window cannot move a course.
	if created.Before(end.AddDate(0, 0, -days-29)) {
		return "Existing"
	}
	return "New"
}
