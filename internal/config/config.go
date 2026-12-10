package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

type Config struct {
	Addr                string
	BaseURL             *url.URL
	DatabasePath        string
	SpotifyClientID     string
	SpotifyClientSecret string
	PollInterval        time.Duration
	NowPlayingInterval  time.Duration
	AllowedUsers        map[string]bool
}

func (c Config) RedirectURL() string {
	return c.BaseURL.JoinPath("auth", "callback").String()
}

func (c Config) SecureCookies() bool { return c.BaseURL.Scheme == "https" }

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// LoadDotEnv sets variables from a KEY=VALUE file, such as .env, without
// overriding anything already set in the environment. A missing file is not
// an error.
func LoadDotEnv(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return fmt.Errorf("%s line %d: expected KEY=VALUE", path, i+1)
		}
		value = strings.TrimSpace(value)
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		if _, set := os.LookupEnv(key); !set {
			os.Setenv(key, value)
		}
	}
	return nil
}

// Load reads configuration from the environment. requireSpotify is false for
// commands, like import, that never talk to Spotify.
func Load(requireSpotify bool) (Config, error) {
	c := Config{
		Addr:                env("REPRISE_ADDR", "127.0.0.1:8080"),
		DatabasePath:        env("REPRISE_DB", "reprise.db"),
		SpotifyClientID:     env("SPOTIFY_CLIENT_ID", ""),
		SpotifyClientSecret: env("SPOTIFY_CLIENT_SECRET", ""),
		AllowedUsers:        map[string]bool{},
	}

	base, err := url.Parse(strings.TrimRight(env("REPRISE_BASE_URL", "http://127.0.0.1:8080"), "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return Config{}, fmt.Errorf("REPRISE_BASE_URL must be an absolute http(s) URL")
	}
	c.BaseURL = base

	interval, err := time.ParseDuration(env("REPRISE_POLL_INTERVAL", "15m"))
	if err != nil || interval < 5*time.Minute || interval > 90*time.Minute {
		return Config{}, errors.New("REPRISE_POLL_INTERVAL must be between 5m and 90m; Spotify only returns your last 50 plays, and its quota is shared across your apps")
	}
	c.PollInterval = interval

	nowPlaying, err := time.ParseDuration(env("REPRISE_NOW_PLAYING_INTERVAL", "1m"))
	if err != nil || nowPlaying < 30*time.Second || nowPlaying > 10*time.Minute {
		return Config{}, errors.New("REPRISE_NOW_PLAYING_INTERVAL must be between 30s and 10m")
	}
	c.NowPlayingInterval = nowPlaying

	for _, u := range strings.Split(env("REPRISE_ALLOWED_USERS", ""), ",") {
		if u = strings.TrimSpace(u); u != "" {
			c.AllowedUsers[u] = true
		}
	}

	if requireSpotify && (c.SpotifyClientID == "" || c.SpotifyClientSecret == "") {
		return Config{}, errors.New("SPOTIFY_CLIENT_ID and SPOTIFY_CLIENT_SECRET are required; create an app at https://developer.spotify.com/dashboard")
	}
	return c, nil
}
