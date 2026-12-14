package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/joshfinnie/reprise/internal/config"
	"github.com/joshfinnie/reprise/internal/importer"
	"github.com/joshfinnie/reprise/internal/poller"
	"github.com/joshfinnie/reprise/internal/social"
	"github.com/joshfinnie/reprise/internal/spotify"
	"github.com/joshfinnie/reprise/internal/store"
	"github.com/joshfinnie/reprise/internal/web"
)

const usage = `Reprise keeps your Spotify listening history in your own database.

Usage:
  reprise serve                        run the web server and Spotify poller
  reprise import -user NAME FILE...    import Spotify or Last.fm exports
  reprise users                        list accounts on this server
  reprise post [-user NAME] [-period 7day] [-limit 5]
                                       print your top artists as a line to share
  reprise backup FILE                  copy the database to FILE, safe while serving;
                                       use - to write the copy to standard output
  reprise version                      print the version

Configuration is read from the environment and from a .env file in the
current directory. See docs/configuration.md.
`

// version is set at build time with -ldflags "-X main.version=v1.2.3".
var version = "dev"

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel()}))
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err := config.LoadDotEnv(".env"); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(ctx, log)
	case "import":
		err = importCmd(ctx, os.Args[2:])
	case "users":
		err = usersCmd(ctx)
	case "backup":
		err = backupCmd(ctx, os.Args[2:])
	case "post":
		err = postCmd(ctx, os.Args[2:])
	case "version", "--version":
		fmt.Println("reprise", version)
		return
	case "-h", "--help", "help":
		fmt.Print(usage)
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func logLevel() slog.Level {
	if os.Getenv("REPRISE_DEBUG") != "" {
		return slog.LevelDebug
	}
	return slog.LevelInfo
}

func serve(ctx context.Context, log *slog.Logger) error {
	cfg, err := config.Load(true)
	if err != nil {
		return err
	}
	db, err := store.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer db.Close()

	sp := spotify.New(cfg.SpotifyClientID, cfg.SpotifyClientSecret, cfg.RedirectURL())
	p := poller.New(db, sp, cfg.PollInterval, log)
	p.NowPlayingInterval = cfg.NowPlayingInterval
	srv, err := web.New(cfg, db, sp, p, log)
	if err != nil {
		return err
	}

	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}

	go p.Run(ctx)
	go p.RunNowPlaying(ctx)
	go housekeeping(ctx, db, log)

	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "version", version, "addr", cfg.Addr, "url", cfg.BaseURL.String(), "poll_interval", cfg.PollInterval)
		errc <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	log.Info("stopped")
	return nil
}

func importCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("import", flag.ExitOnError)
	username := fs.String("user", "", "username to import into (see `reprise users`)")
	fs.Parse(args)
	if *username == "" || fs.NArg() == 0 {
		return errors.New("usage: reprise import -user NAME FILE...")
	}
	cfg, err := config.Load(false)
	if err != nil {
		return err
	}
	db, err := store.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer db.Close()
	u, err := db.UserByUsername(ctx, *username)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("no user named %q; sign in through the web UI first, then run `reprise users`", *username)
	}
	if err != nil {
		return err
	}

	var total importer.Result
	for _, path := range fs.Args() {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		res, err := importer.Parse(filepath.Base(path), data)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		fmt.Printf("%s: %d plays, %d skipped\n", path, len(res.Plays), res.Skipped)
		total.Plays = append(total.Plays, res.Plays...)
		total.Skipped += res.Skipped
	}
	added, err := db.AddPlays(ctx, u.ID, total.Plays)
	if err != nil {
		return err
	}
	fmt.Printf("Added %d new plays for %s (%d already stored, %d skipped as too short, private, or not music).\n",
		added, u.Username, len(total.Plays)-added, total.Skipped)
	return nil
}

func usersCmd(ctx context.Context) error {
	cfg, err := config.Load(false)
	if err != nil {
		return err
	}
	db, err := store.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer db.Close()
	users, err := db.Users(ctx)
	if err != nil {
		return err
	}
	if len(users) == 0 {
		fmt.Println("No users yet. Sign in through the web UI to create one.")
		return nil
	}
	for _, u := range users {
		fmt.Printf("%s\t%s\n", u.Username, u.DisplayName)
	}
	return nil
}

func postCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("post", flag.ExitOnError)
	username := fs.String("user", "", "account to summarize; optional when the server has one account")
	periodKey := fs.String("period", "7day", "7day, 1month, 3month, 6month, 12month, or overall")
	limit := fs.Int("limit", 5, "number of artists, 1 to 50")
	fs.Parse(args)
	if fs.NArg() > 0 {
		return errors.New("usage: reprise post [-user NAME] [-period 7day] [-limit 5]")
	}
	period, err := social.PeriodFor(*periodKey)
	if err != nil {
		return err
	}
	if *limit < 1 || *limit > 50 {
		return errors.New("-limit must be between 1 and 50")
	}
	cfg, err := config.Load(false)
	if err != nil {
		return err
	}
	db, err := store.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer db.Close()

	var u store.User
	if *username != "" {
		u, err = db.UserByUsername(ctx, *username)
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no user named %q; run `reprise users` to see the accounts", *username)
		}
		if err != nil {
			return err
		}
	} else {
		users, err := db.Users(ctx)
		if err != nil {
			return err
		}
		if len(users) != 1 {
			return fmt.Errorf("this server has %d accounts; pick one with -user (see `reprise users`)", len(users))
		}
		u = users[0]
	}

	artists, err := db.TopArtists(ctx, u.ID, period.Since(time.Now()), *limit)
	if err != nil {
		return err
	}
	if len(artists) == 0 {
		return fmt.Errorf("%s has no plays %s", u.Username, period.Phrase)
	}
	fmt.Println(social.Post(artists, period))
	return nil
}

// housekeeping removes expired sessions and deletes accounts whose Spotify
// access was revoked more than store.RevokedRetention ago. It runs hourly, so
// deletion always lands inside Spotify's five-day limit.
func housekeeping(ctx context.Context, db *store.Store, log *slog.Logger) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if err := db.DeleteExpiredSessions(ctx); err != nil {
			log.Warn("delete expired sessions", "err", err)
		}
		n, err := db.PurgeRevoked(ctx, time.Now().Add(-store.RevokedRetention))
		if err != nil {
			log.Error("purge revoked accounts", "err", err)
		} else if n > 0 {
			log.Info("deleted accounts whose Spotify access was revoked", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func backupCmd(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: reprise backup FILE")
	}
	cfg, err := config.Load(false)
	if err != nil {
		return err
	}
	db, err := store.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer db.Close()
	if args[0] != "-" {
		if err := db.Backup(ctx, args[0]); err != nil {
			return err
		}
		fmt.Println("Backed up", cfg.DatabasePath, "to", args[0])
		return nil
	}
	dir, err := os.MkdirTemp("", "reprise-backup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "reprise.db")
	if err := db.Backup(ctx, tmp); err != nil {
		return err
	}
	f, err := os.Open(tmp)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(os.Stdout, f)
	return err
}
