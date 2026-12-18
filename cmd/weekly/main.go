// Command weekly exports read-only discovery changes and job failures as JSON.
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

	"lingq_upload/internal/ranking"
	"lingq_upload/internal/storage"
	"lingq_upload/internal/weekly"
)

func main() {
	if len(os.Args) == 3 && os.Args[1] == "measure" {
		if err := measure(os.Args[2], os.Stdin, os.Stderr, os.Stdout, time.Now); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout, time.Now()); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer, now time.Time) error {
	flags := flag.NewFlagSet("weekly", flag.ContinueOnError)
	path := flags.String("db", ".lingq/analytics.sqlite", "existing private discovery database")
	tz := flags.String("timezone", "Asia/Singapore", "IANA timezone for the seven-day window")
	until := flags.String("until", "", "optional RFC3339 window end, default now")
	var files []string
	flags.Func("review", "reviewed pair metadata file (repeatable)", func(path string) error {
		files = append(files, path)
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *path == "" || *tz == "" {
		return errors.New("expected -db, -timezone and no positional arguments")
	}
	zone, err := time.LoadLocation(*tz)
	if err != nil {
		return errors.New("invalid report timezone")
	}
	end := now
	if *until != "" {
		end, err = time.Parse(time.RFC3339, *until)
		if err != nil || end.After(now) || end.Year() < 2 {
			return errors.New("invalid or future report end")
		}
	}
	reviews, err := ranking.LoadReviews(files)
	if err != nil {
		return err
	}
	db, err := storage.OpenReadOnly(ctx, *path)
	if err != nil {
		return errors.New("cannot open private discovery database")
	}
	report, err := weekly.Build(ctx, db, end.In(zone), reviews)
	if err != nil {
		return errors.New("cannot build report, check the catalog and review inputs")
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}
