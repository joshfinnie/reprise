// Package importer reads listening history exports from Spotify and Last.fm.
//
// Supported inputs:
//   - Spotify "Extended streaming history" (Streaming_History_Audio_*.json)
//   - Spotify "Account data" streaming history (StreamingHistory_music_*.json)
//   - Last.fm CSV exports from lastfm.ghan.nl or benjaminbenben's lastfm-to-csv
//   - A .zip of any of the above, as Spotify delivers them
package importer

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/joshfinnie/reprise/internal/store"
)

// MinPlayed is the shortest listen that counts as a play, matching the
// Last.fm rule that a track must play for at least 30 seconds.
const MinPlayed = 30 * time.Second

type Result struct {
	Plays   []store.Play
	Files   int
	Skipped int
}

func (r *Result) merge(o Result) {
	r.Plays = append(r.Plays, o.Plays...)
	r.Files += o.Files
	r.Skipped += o.Skipped
}

var ErrUnrecognized = errors.New("not a recognized Spotify or Last.fm export")

// Parse reads one file. name is used only to pick the format.
func Parse(name string, data []byte) (Result, error) {
	switch strings.ToLower(path.Ext(name)) {
	case ".zip":
		return parseZip(data)
	case ".csv":
		return parseLastfmCSV(data)
	case ".json":
		return parseSpotifyJSON(data)
	}
	return Result{}, fmt.Errorf("%s: %w", name, ErrUnrecognized)
}

func parseZip(data []byte) (Result, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return Result{}, err
	}
	var total Result
	for _, f := range zr.File {
		base := path.Base(f.Name)
		if f.FileInfo().IsDir() || strings.HasPrefix(base, ".") || !isHistoryFile(base) {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return Result{}, fmt.Errorf("%s: %w", f.Name, err)
		}
		body, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return Result{}, fmt.Errorf("%s: %w", f.Name, err)
		}
		r, err := Parse(base, body)
		if errors.Is(err, ErrUnrecognized) {
			continue
		}
		if err != nil {
			return Result{}, fmt.Errorf("%s: %w", f.Name, err)
		}
		total.merge(r)
	}
	if total.Files == 0 {
		return Result{}, ErrUnrecognized
	}
	return total, nil
}

func isHistoryFile(name string) bool {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".csv"):
		return true
	case strings.HasSuffix(lower, ".json"):
		return strings.Contains(lower, "streaming_history_audio") ||
			strings.HasPrefix(lower, "streaminghistory") && !strings.Contains(lower, "podcast") && !strings.Contains(lower, "video")
	}
	return false
}

type spotifyRecord struct {
	// Extended streaming history
	TS          string `json:"ts"`
	MsPlayed    *int64 `json:"ms_played"`
	TrackName   string `json:"master_metadata_track_name"`
	ArtistName  string `json:"master_metadata_album_artist_name"`
	AlbumName   string `json:"master_metadata_album_album_name"`
	TrackURI    string `json:"spotify_track_uri"`
	Incognito   bool   `json:"incognito_mode"`
	EpisodeName string `json:"episode_name"`

	// Account data streaming history
	EndTime     string `json:"endTime"`
	ArtistName2 string `json:"artistName"`
	TrackName2  string `json:"trackName"`
	MsPlayed2   *int64 `json:"msPlayed"`
}

func parseSpotifyJSON(data []byte) (Result, error) {
	var records []spotifyRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return Result{}, ErrUnrecognized
	}
	res := Result{Files: 1}
	for i, rec := range records {
		switch {
		case rec.TS != "" && rec.MsPlayed != nil:
			if rec.TrackName == "" || rec.ArtistName == "" || rec.Incognito {
				res.Skipped++
				continue
			}
			end, err := time.Parse(time.RFC3339, rec.TS)
			if err != nil {
				return Result{}, fmt.Errorf("record %d: bad ts %q", i, rec.TS)
			}
			played := time.Duration(*rec.MsPlayed) * time.Millisecond
			if played < MinPlayed {
				res.Skipped++
				continue
			}
			res.Plays = append(res.Plays, store.Play{
				Artist:    rec.ArtistName,
				Track:     rec.TrackName,
				Album:     rec.AlbumName,
				StartedAt: end.Add(-played),
				MsPlayed:  *rec.MsPlayed,
				SpotifyID: strings.TrimPrefix(rec.TrackURI, "spotify:track:"),
				Source:    store.SourceSpotifyExport,
			})
		case rec.EndTime != "" && rec.MsPlayed2 != nil:
			if rec.TrackName2 == "" || rec.ArtistName2 == "" || rec.ArtistName2 == "Unknown Artist" {
				res.Skipped++
				continue
			}
			end, err := time.ParseInLocation("2006-01-02 15:04", rec.EndTime, time.UTC)
			if err != nil {
				return Result{}, fmt.Errorf("record %d: bad endTime %q", i, rec.EndTime)
			}
			played := time.Duration(*rec.MsPlayed2) * time.Millisecond
			if played < MinPlayed {
				res.Skipped++
				continue
			}
			res.Plays = append(res.Plays, store.Play{
				Artist:    rec.ArtistName2,
				Track:     rec.TrackName2,
				StartedAt: end.Add(-played),
				MsPlayed:  *rec.MsPlayed2,
				Source:    store.SourceSpotifyExport,
			})
		default:
			if i == 0 {
				return Result{}, ErrUnrecognized
			}
			res.Skipped++
		}
	}
	return res, nil
}

// parseLastfmCSV accepts two layouts:
//   - lastfm.ghan.nl: header "uts,utc_time,artist,artist_mbid,album,album_mbid,track,track_mbid"
//   - lastfm-to-csv: no header, columns artist,album,track,"02 Jan 2006 15:04"
func parseLastfmCSV(data []byte) (Result, error) {
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	rows, err := r.ReadAll()
	if err != nil {
		return Result{}, fmt.Errorf("read csv: %w", err)
	}
	if len(rows) == 0 {
		return Result{}, ErrUnrecognized
	}
	res := Result{Files: 1}
	header := rows[0]
	if col := columnIndex(header); col["uts"] >= 0 && col["artist"] >= 0 && col["track"] >= 0 {
		for _, row := range rows[1:] {
			uts, err := strconv.ParseInt(field(row, col["uts"]), 10, 64)
			artist, track := field(row, col["artist"]), field(row, col["track"])
			if err != nil || uts <= 0 || artist == "" || track == "" {
				res.Skipped++
				continue
			}
			res.Plays = append(res.Plays, store.Play{
				Artist:    artist,
				Track:     track,
				Album:     field(row, col["album"]),
				StartedAt: time.Unix(uts, 0),
				Source:    store.SourceLastfmExport,
			})
		}
		return res, nil
	}

	if len(header) < 4 {
		return Result{}, ErrUnrecognized
	}
	for i, row := range rows {
		if len(row) < 4 || row[0] == "" || row[2] == "" || row[3] == "" {
			res.Skipped++
			continue
		}
		ts, err := time.ParseInLocation("02 Jan 2006 15:04", strings.TrimSpace(row[3]), time.UTC)
		if err != nil {
			if i == 0 {
				return Result{}, ErrUnrecognized
			}
			res.Skipped++
			continue
		}
		res.Plays = append(res.Plays, store.Play{
			Artist:    row[0],
			Album:     row[1],
			Track:     row[2],
			StartedAt: ts,
			Source:    store.SourceLastfmExport,
		})
	}
	return res, nil
}

func columnIndex(header []string) map[string]int {
	col := map[string]int{"uts": -1, "artist": -1, "album": -1, "track": -1}
	for i, h := range header {
		h = strings.ToLower(strings.TrimSpace(h))
		if _, ok := col[h]; ok {
			col[h] = i
		}
	}
	return col
}

func field(row []string, i int) string {
	if i < 0 || i >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[i])
}
