package main

import (
	"context"
	"errors"
	"flag"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"gocms/internal/db"
	"gocms/internal/embedded"
	"gocms/internal/imageopt"
	"gocms/internal/nginxguard"
	"gocms/internal/site"
	"gocms/internal/theme"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "nginx":
			if err := runNginx(os.Args[2:]); err != nil && !errors.Is(err, flag.ErrHelp) {
				log.Fatal(err)
			}
			return
		case "init-nginx": // Compatibility for commands shown by previously installed root helpers.
			if err := setupNginx(os.Args[2:]); err != nil && !errors.Is(err, flag.ErrHelp) {
				log.Fatal(err)
			}
			return
		case "admin-path":
			if err := runAdminPath(os.Args[2:], os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
				log.Fatal(err)
			}
			return
		case "__nginx-control":
			if err := nginxguard.RunControl(os.Args[2:], os.Stdin, os.Stdout); err != nil {
				log.Fatal(err)
			}
			return
		}
	}
	if imageopt.RunWorker() {
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "__apply-update" {
		if err := site.ApplyUpdate(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}

	defaults := runtimeDefaults()
	root := flag.String("root", defaults.root, "published public root")
	databasePath := flag.String("db", defaults.database, "SQLite database path")
	address := flag.String("addr", ":8080", "HTTP listen address")
	templates := flag.String("templates", defaults.templates, "Go template directory")
	data := flag.String("data", defaults.data, "publication state directory")
	frontend := flag.String("frontend", defaults.frontend, "built admin SPA; empty uses the embedded SPA")
	frontendDev := flag.String("frontend-dev", defaults.frontendDev, "Vite dev server URL to proxy /admin/ (e.g. http://127.0.0.1:1244); empty disables dev proxy")
	assets := flag.String("assets", defaults.assets, "public resource directory")
	themeOverride := flag.String("theme", "", "theme resource directory override")
	timezone := flag.String("timezone", "", "IANA time zone used for access statistics day boundaries (empty uses the system zone)")
	accessLogDays := flag.Int("access-log-days", 3, "retention in days for the public access log")
	storefront := flag.String("storefront", defaults.storefront, "built customer SPA; empty uses embedded resources")
	storefrontDev := flag.String("storefront-dev", defaults.storefrontDev, "customer Vite dev server URL; empty disables dev proxy")
	flag.Parse()

	if *templates == "" {
		log.Fatal("template directory is empty")
	}
	if err := embedded.EnsureTemplates(filepath.Clean(*templates)); err != nil {
		log.Fatal(err)
	}
	var embeddedFrontend fs.FS
	if *frontend == "" {
		prepared, err := embedded.FrontendFS()
		if err != nil {
			log.Fatal(err)
		}
		embeddedFrontend = prepared
	}
	database, err := db.Open(*databasePath)
	if err != nil {
		log.Fatal(err)
	}
	defer database.Close()
	if err := db.CreateSchema(context.Background(), database); err != nil {
		log.Fatal(err)
	}
	if err := database.Ping(); err != nil {
		log.Fatalf("cannot use SQLite database %s: %v; run cmd/migrate first", *databasePath, err)
	}
	themeDir := filepath.Join(*assets, "1", "themes")
	if _, err := os.Stat(themeDir); os.IsNotExist(err) {
		themeDir = filepath.Join(*assets, "theme")
	}
	themeDefinition, err := theme.Resolve(themeDir, *data, *themeOverride, *templates)
	if err != nil {
		log.Fatal(err)
	}

	server, err := site.New(database, filepath.Clean(*root))
	if err != nil {
		log.Fatal(err)
	}
	server.ConfigurePublishing(themeDefinition.TemplatesRoot, *data, *frontend, *assets, themeDefinition.AssetsRoot)
	if err := server.ConfigurePaymentKey(*data); err != nil {
		log.Fatal(err)
	}
	if err := server.ConfigureGeography(*data); err != nil {
		log.Fatal(err)
	}
	defer server.CloseGeography()
	server.ConfigureThemeCatalog(themeDir, *data, themeDefinition)
	accessLogLocation := time.Local
	if strings.TrimSpace(*timezone) != "" {
		loaded, err := time.LoadLocation(strings.TrimSpace(*timezone))
		if err != nil {
			log.Fatalf("invalid timezone %q: %v", *timezone, err)
		}
		accessLogLocation = loaded
	}
	server.ConfigureAccessLogs(accessLogLocation, *accessLogDays)
	if embeddedFrontend != nil {
		server.ConfigureEmbeddedFrontend(embeddedFrontend)
	}
	if *frontendDev != "" {
		if err := server.ConfigureFrontendDev(*frontendDev); err != nil {
			log.Fatalf("invalid frontend-dev URL %q: %v", *frontendDev, err)
		}
	}
	bundledStorefront, _ := embedded.StorefrontFS()
	if err := server.ConfigureStorefront(*storefront, *storefrontDev, bundledStorefront); err != nil {
		log.Fatalf("invalid storefront configuration: %v", err)
	}
	if err := server.ConfigureMediaStorage(*data); err != nil {
		log.Fatal(err)
	}
	if err := server.ConfigureMemberLoginKey(*data); err != nil {
		log.Fatal(err)
	}
	httpServer := &http.Server{
		Addr:    *address,
		Handler: server.Handler(),
	}

	shutdownCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	migrationCtx, cancelMigration := context.WithTimeout(shutdownCtx, 45*time.Second)
	if err := server.StartReadPool(migrationCtx); err != nil {
		log.Fatalf("initialize sqlite read pool: %v", err)
	}
	defer server.CloseReadPool()
	if err := server.StartAccessLogWriter(migrationCtx); err != nil {
		log.Printf("access log database unavailable: %v", err)
	}
	cancelMigration()
	if err := server.ConfigureDatabaseBackup(shutdownCtx, *data, accessLogLocation); err != nil {
		log.Fatal(err)
	}
	server.StartDatabaseBackupMaintenance()
	server.StartAccessLogMaintenance(shutdownCtx)
	server.StartAccessLogMetrics(shutdownCtx)
	server.StartPaymentMaintenance(shutdownCtx)
	server.StartSecurityMaintenance(shutdownCtx)

	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-shutdownCtx.Done()
		timeoutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(timeoutCtx); err != nil {
			log.Printf("HTTP shutdown: %v", err)
			_ = httpServer.Close()
		}
	}()

	log.Printf("Go site listening on http://%s (admin: %s/)", *address, server.AdminBasePath())
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Printf("HTTP server: %v", err)
		stop()
		<-shutdownDone
		closeAccessLogWriter(server)
		os.Exit(1)
	}
	<-shutdownDone
	closeAccessLogWriter(server)
}

func closeAccessLogWriter(server *site.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.CloseAccessLogWriter(ctx); err != nil {
		log.Printf("flush access logs on shutdown: %v", err)
	}
}

type runtimePathDefaults struct {
	root, database, templates, data, frontend, frontendDev, assets, storefront, storefrontDev string
}

func runtimeDefaults() runtimePathDefaults {
	workingDirectory, err := os.Getwd()
	if err == nil && isDirectory(filepath.Join(workingDirectory, "templates")) &&
		isDirectory(filepath.Join(workingDirectory, "..", "assets")) {
		return runtimePathDefaults{
			root:          filepath.Join("..", "web"),
			database:      filepath.Join("..", "data", "site.db"),
			templates:     "templates",
			data:          filepath.Join("..", "data"),
			frontend:      filepath.Join("..", "frontend", "dist"),
			frontendDev:   "http://127.0.0.1:1244",
			storefront:    filepath.Join("..", "storefront", "dist"),
			storefrontDev: "http://127.0.0.1:1245",
			assets:        filepath.Join("..", "assets"),
		}
	}

	installRoot := workingDirectory
	if executable, err := os.Executable(); err == nil {
		executableDirectory := filepath.Dir(executable)
		if filepath.Base(executableDirectory) == "bin" {
			installRoot = filepath.Dir(executableDirectory)
		} else {
			installRoot = executableDirectory
		}
	}
	return runtimePathDefaults{
		root:        filepath.Join(installRoot, "web"),
		database:    filepath.Join(installRoot, "data", "site.db"),
		templates:   filepath.Join(installRoot, "templates"),
		data:        filepath.Join(installRoot, "data"),
		frontend:    "",
		frontendDev: "",
		assets:      filepath.Join(installRoot, "assets"),
	}
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
