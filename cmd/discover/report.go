package main

import (
	"encoding/json"
	"errors"
	"time"

	"lingq_upload/internal/candidate"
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
	var reviews []candidate.Document
	for _, file := range files {
		data, _, err := readFile(file)
		if err != nil {
			return err
		}
		doc, err := candidate.Parse(data)
		if err != nil {
			return errors.New("invalid pair review metadata")
		}
		reviews = append(reviews, doc)
	}
	result, err := ranking.Build(entries, reviews, now)
	if err != nil {
		return err
	}
	return enc.Encode(result)
}
