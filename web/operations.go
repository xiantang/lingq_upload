package web

import (
	"context"
	"net/http"
	"time"

	"lingq_upload/internal/storage"
)

func (p *page) loadOperations(ctx context.Context, db *storage.Store, query string, now time.Time) int {
	if query != "" {
		return http.StatusBadRequest
	}
	report, err := db.Operations(ctx)
	if err != nil {
		return http.StatusInternalServerError
	}
	p.Heading = "运营概览"
	p.Ops = report
	p.Overview = overview{
		ObservedAt: report.ObservedAt, LastSyncAt: report.LastSyncAt, LastStatus: report.LastSyncStatus,
	}
	if report.ObservedAt != "" {
		observed, err := time.Parse(time.RFC3339Nano, report.ObservedAt)
		if err != nil {
			return http.StatusInternalServerError
		}
		p.Stale = now.Sub(observed) > 36*time.Hour
	}
	return http.StatusOK
}
