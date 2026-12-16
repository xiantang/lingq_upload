package discovery

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"
)

const maxResponseSize = 8 << 20

// fetch makes a bounded public catalog request. Only the provider interprets
// status codes and response bodies. Never forward credentials or follow links
// from a response automatically.
func fetch(ctx context.Context, client *http.Client, address string) ([]byte, int, error) {
	if client == nil {
		return nil, 0, errors.New("catalog network access is disabled")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil || req.URL.User != nil {
		return nil, 0, errors.New("invalid catalog request")
	}
	req.Header.Set("User-Agent", "LingQ-Content-Engine/1.0 (+https://github.com/xiantang/lingq_upload)")
	public := *client
	public.Jar = nil
	public.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if public.Timeout <= 0 || public.Timeout > 30*time.Second {
		public.Timeout = 30 * time.Second
	}
	response, err := public.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, errors.New("catalog request failed")
	}
	defer response.Body.Close()
	status := response.StatusCode
	if status >= 300 && status < 400 {
		return nil, status, errors.New("unexpected catalog redirect")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxResponseSize+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, status, ctx.Err()
		}
		return nil, status, errors.New("incomplete catalog response")
	}
	if len(data) > maxResponseSize {
		return nil, status, errors.New("catalog response exceeds 8 MiB")
	}
	return data, status, nil
}
