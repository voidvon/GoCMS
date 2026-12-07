package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"gocms/internal/db"
)

func runAdminPath(args []string, out io.Writer) error {
	defaults := runtimeDefaults()
	fs := flag.NewFlagSet("admin-path", flag.ContinueOnError)
	fs.SetOutput(out)
	databasePath := fs.String("db", defaults.database, "SQLite database path")
	reset := fs.Bool("reset", false, "reset admin entry path to /admin")
	setPath := fs.String("set", "", "set custom admin entry path (e.g. /my-panel)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *reset && *setPath != "" {
		return errors.New("-reset and -set cannot be used together")
	}
	database, err := db.Open(*databasePath)
	if err != nil {
		return err
	}
	defer database.Close()
	ctx := context.Background()
	if err := db.EnsureAdminSettings(ctx, database); err != nil {
		return err
	}
	switch {
	case *reset:
		saved, err := db.SaveAdminPath(ctx, database, db.DefaultAdminPath)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "Admin entry path reset to %s (restart the running service to apply).\n", saved)
		return err
	case *setPath != "":
		saved, err := db.SaveAdminPath(ctx, database, *setPath)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "Admin entry path set to %s (restart the running service to apply).\n", saved)
		return err
	default:
		current, err := db.LoadAdminPath(ctx, database)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, current)
		return err
	}
}
