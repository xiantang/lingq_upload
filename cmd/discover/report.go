package main

import (
	"encoding/json"
	"time"

	"lingq_upload/internal/discovery"
	"lingq_upload/internal/ranking"
)

func report(enc *json.Encoder, command string, entries []discovery.Entry, edition, recording string, files []string, now time.Time) error {
	switch command {
	case "match":
		return enc.Encode(discovery.Matches(entries))
	case "pair":
		doc, err := ranking.Draft(entries, edition, recording)
		if err != nil {
			return err
		}
		return enc.Encode(doc)
	}
	reviews, err := ranking.LoadReviews(files)
	if err != nil {
		return err
	}
	result, err := ranking.Build(entries, reviews, now)
	if err != nil {
		return err
	}
	return enc.Encode(result)
}
