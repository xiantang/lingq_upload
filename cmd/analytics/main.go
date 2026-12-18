// Command analytics manages private, local LingQ analytics snapshots.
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
	"strconv"
	"strings"
	"time"

	"lingq_upload/internal/lingq"
	"lingq_upload/internal/storage"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
			os.Exit(124)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	command := "init"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet("analytics "+command, flag.ContinueOnError)
	path := flags.String("db", ".lingq/analytics.sqlite", "local SQLite database path")
	var file, language string
	var account, course int64
	switch command {
	case "reconcile", "revenue":
		flags.Int64Var(&account, "account", 0, "LingQ account ID")
		if command == "reconcile" {
			flags.StringVar(&file, "file", "", "private reconciliation JSON file")
		}
	case "rights", "review-rights":
		flags.Func("course", "single English course ID, including private or external courses", func(value string) error {
			id, err := strconv.ParseInt(value, 10, 64)
			if err != nil || id <= 0 || course != 0 {
				return errors.New("expected one positive course ID")
			}
			course = id
			return nil
		})
		if command == "review-rights" {
			flags.StringVar(&file, "file", "", "private rights review JSON file")
		}
	case "backup", "restore", "import":
		flags.StringVar(&file, "file", "", "backup database or import JSON file")
	case "sync", "daily":
		flags.StringVar(&language, "language", "en", "LingQ language code")
		if command == "daily" {
			flags.Int64Var(&account, "account", 0, "LingQ account ID")
		}
	case "init", "validate", "points":
	default:
		return errors.New("expected init, sync, import, points, reconcile, revenue, rights, review-rights, daily, validate, backup or restore")
	}
	flags.Usage = func() {
		fmt.Fprintln(flags.Output(), "Usage: analytics [init|sync|import|points|reconcile|revenue|rights|review-rights|daily|validate|backup|restore] [flags]")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected arguments after flags")
	}
	if flags.Lookup("file") != nil && file == "" {
		return errors.New("-file is required")
	}
	switch command {
	case "restore":
		return storage.Restore(ctx, file, *path)
	case "daily", "validate", "backup", "reconcile", "revenue", "rights", "review-rights":
		if _, err := os.Stat(*path); err != nil {
			return fmt.Errorf("open existing database: %w", err)
		}
	}
	db, err := storage.Open(ctx, *path)
	if err != nil {
		return err
	}
	var report string
	switch command {
	case "init":
		fmt.Println("Analytics database ready:", *path)
		return nil
	case "sync":
		return syncCatalog(ctx, db, language, lingq.FetchCatalog)
	case "points":
		b, err := lingq.FetchPoints(ctx, os.Getenv("APIKey"))
		if err != nil {
			return err
		}
		b.ObservedAt = time.Now().UTC()
		b.Status = "complete"
		b.RunID = "points-" + b.ObservedAt.Format(time.RFC3339Nano)
		if err := db.Import(ctx, b); err != nil {
			return err
		}
		fmt.Printf("Recorded %d point transactions.\n", len(b.Transactions))
		return nil
	case "reconcile":
		data, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("read private configuration: %w", err)
		}
		return db.SetRevenueConfig(ctx, account, data)
	case "revenue":
		summary, err := db.Revenue(ctx, account)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(summary)
	case "import":
		return importFile(ctx, db, file)
	case "rights":
		var register storage.RightsReport
		if course != 0 {
			register, err = db.RightsForCourse(ctx, course)
		} else {
			register, err = db.Rights(ctx)
		}
		if err != nil {
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(register)
	case "review-rights":
		data, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("read private reviews: %w", err)
		}
		if course != 0 {
			return db.ImportCourseRights(ctx, course, data)
		}
		return db.ImportRights(ctx, data)
	case "backup":
		return db.Backup(ctx, file)
	case "validate":
		report, err = db.Validate(ctx)
	case "daily":
		if account <= 0 {
			return errors.New("daily requires a positive -account ID")
		}
		report, err = db.Daily(ctx, account, language)
	}
	if err != nil {
		return err
	}
	_, err = fmt.Println(report)
	return err
}

type catalogFetcher func(context.Context, string, string) (storage.Batch, error)

func syncCatalog(ctx context.Context, db *storage.Store, language string, fetch catalogFetcher) error {
	token := os.Getenv("APIKey")
	if strings.TrimSpace(token) == "" {
		return errors.New("sync requires the APIKey environment variable")
	}
	b, err := fetch(ctx, token, language)
	b.CatalogLanguage = language
	b.ObservedAt = time.Now().UTC()
	b.RunID = "catalog-" + language + "-" + b.ObservedAt.Format(time.RFC3339Nano)
	if err != nil {
		if b.AccountID > 0 && ctx.Err() == nil {
			b.Status = "failed"
			return errors.Join(err, db.Import(ctx, b))
		}
		return err
	}
	b.Status = "complete"
	if err := db.Import(ctx, b); err != nil {
		return err
	}
	fmt.Printf("Account %d: recorded %d courses and %d lessons at %s\n",
		b.AccountID, len(b.Courses), len(b.Lessons), b.ObservedAt.Format(time.RFC3339))
	return nil
}

func importFile(ctx context.Context, db *storage.Store, file string) error {
	f, err := os.Open(file)
	if err != nil {
		return fmt.Errorf("open import file: %w", err)
	}
	defer f.Close()
	var b storage.Batch
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return errors.New("invalid analytics batch, check the JSON fields and types")
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return errors.New("expected exactly one JSON batch")
	}
	return db.Import(ctx, b)
}
