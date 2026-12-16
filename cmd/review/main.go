// Command review inspects private candidates and records local decisions.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"lingq_upload/internal/candidate"
	"lingq_upload/internal/review"
	"lingq_upload/internal/storage"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, time.Now()); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer, now time.Time) error {
	const usage = "usage: review assess|show|approve|check|history|revoke [flags]"
	if len(args) == 0 {
		return errors.New(usage)
	}
	command := args[0]
	flags := flag.NewFlagSet("review "+command, flag.ContinueOnError)
	var path, file, id, reviewer, reason, confirmation string
	var account, event int64
	if command != "assess" {
		flags.StringVar(&path, "db", ".lingq/analytics.sqlite", "initialized private database")
		flags.Int64Var(&account, "account", 0, "LingQ account ID")
	}
	switch command {
	case "assess", "show", "approve", "check":
		flags.StringVar(&file, "file", "", "private metadata.json beside the reviewed assets")
	case "history", "revoke":
		flags.StringVar(&id, "id", "", "candidate ID")
	default:
		return errors.New(usage)
	}
	if command == "approve" || command == "revoke" {
		flags.StringVar(&reviewer, "reviewer", "", "reviewer identifier")
		flags.StringVar(&reason, "reason", "", "decision rationale")
		if command == "approve" {
			flags.StringVar(&confirmation, "confirm", "", "confirmation from review show")
		} else {
			flags.Int64Var(&event, "event", 0, "ID of the approval to revoke")
		}
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 || (flags.Lookup("file") != nil && file == "") || (flags.Lookup("id") != nil && id == "") {
		return errors.New("expected the subcommand's -file or -id and no positional arguments")
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	if command == "assess" {
		b, err := os.ReadFile(file)
		if err != nil {
			return errors.New("cannot read candidate metadata")
		}
		doc, err := candidate.Parse(b)
		if err != nil {
			return err
		}
		if doc.Candidate == nil {
			return errors.New("legacy metadata has no rights assessment")
		}
		return enc.Encode(candidate.Evaluate(*doc.Candidate, now))
	}
	if account <= 0 {
		return errors.New("positive -account required")
	}
	// Require an explicit analytics init for upgrades. A typo must not create
	// an empty, separate approval ledger.
	db, err := storage.OpenReadOnly(ctx, path)
	if err != nil {
		return err
	}
	if command == "approve" || command == "revoke" {
		if reviewer == "" || reason == "" {
			return errors.New("-reviewer and -reason required")
		}
		db, err := storage.Open(ctx, path)
		if err != nil {
			return err
		}
		if command == "approve" {
			err = review.Approve(ctx, db, account, file, confirmation, reviewer, reason, now)
		} else {
			err = review.Revoke(ctx, db, account, id, event, reviewer, reason)
		}
		if err != nil {
			return err
		}
		return enc.Encode(map[string]string{"recorded": command})
	}
	switch command {
	case "show":
		report, err := review.Inspect(ctx, db, account, file, now)
		if err != nil {
			return err
		}
		return enc.Encode(report)
	case "history":
		history, err := db.ApprovalHistory(ctx, account, id)
		if err != nil {
			return err
		}
		return enc.Encode(history)
	default:
		if err := review.CheckShared(ctx, db, account, file, now); err != nil {
			return err
		}
		return enc.Encode(map[string]bool{"approved": true})
	}
}
