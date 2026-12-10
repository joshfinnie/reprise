package importer

import (
	"archive/zip"
	"bytes"
	"errors"
	"testing"
	"time"
)

const extended = `[
 {"ts":"2024-05-01T10:03:00Z","ms_played":180000,"master_metadata_track_name":"Archangel","master_metadata_album_artist_name":"Burial","master_metadata_album_album_name":"Untrue","spotify_track_uri":"spotify:track:abc","incognito_mode":false},
 {"ts":"2024-05-01T10:04:00Z","ms_played":5000,"master_metadata_track_name":"Ghost Hardware","master_metadata_album_artist_name":"Burial","master_metadata_album_album_name":"Untrue","spotify_track_uri":"spotify:track:def"},
 {"ts":"2024-05-01T11:00:00Z","ms_played":900000,"master_metadata_track_name":null,"master_metadata_album_artist_name":null,"episode_name":"A podcast"},
 {"ts":"2024-05-01T12:00:00Z","ms_played":200000,"master_metadata_track_name":"Secret","master_metadata_album_artist_name":"Someone","incognito_mode":true}
]`

func TestParseSpotifyExtended(t *testing.T) {
	res, err := Parse("Streaming_History_Audio_2024.json", []byte(extended))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Plays) != 1 || res.Skipped != 3 {
		t.Fatalf("plays=%d skipped=%d, want 1 and 3", len(res.Plays), res.Skipped)
	}
	p := res.Plays[0]
	if p.Artist != "Burial" || p.Track != "Archangel" || p.Album != "Untrue" || p.SpotifyID != "abc" {
		t.Fatalf("unexpected play %+v", p)
	}
	if want := time.Date(2024, 5, 1, 10, 0, 0, 0, time.UTC); !p.StartedAt.Equal(want) {
		t.Fatalf("StartedAt = %s, want %s (end time minus ms_played)", p.StartedAt, want)
	}
}

func TestParseSpotifyAccountData(t *testing.T) {
	data := `[{"endTime":"2023-01-02 08:30","artistName":"Air","trackName":"La femme d'argent","msPlayed":420000},
	          {"endTime":"2023-01-02 08:31","artistName":"Air","trackName":"Sexy Boy","msPlayed":1000}]`
	res, err := Parse("StreamingHistory_music_0.json", []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Plays) != 1 || res.Skipped != 1 {
		t.Fatalf("plays=%d skipped=%d", len(res.Plays), res.Skipped)
	}
	if want := time.Date(2023, 1, 2, 8, 23, 0, 0, time.UTC); !res.Plays[0].StartedAt.Equal(want) {
		t.Fatalf("StartedAt = %s, want %s", res.Plays[0].StartedAt, want)
	}
}

func TestParseLastfmCSV(t *testing.T) {
	ghan := "uts,utc_time,artist,artist_mbid,album,album_mbid,track,track_mbid\n" +
		"1700000000,\"14 Nov 2023, 22:13\",Portishead,,Dummy,,Roads,\n" +
		",,Now Playing,,,,,\n"
	res, err := Parse("scrobbles.csv", []byte(ghan))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Plays) != 1 || res.Skipped != 1 || res.Plays[0].StartedAt.Unix() != 1700000000 || res.Plays[0].Album != "Dummy" {
		t.Fatalf("ghan: %+v skipped=%d", res.Plays, res.Skipped)
	}

	plain := "\xef\xbb\xbfMassive Attack,Mezzanine,Teardrop,\"02 Mar 2019 09:15\"\nMassive Attack,,Angel,02 Mar 2019 09:10\n"
	res, err = Parse("lastfm.csv", []byte(plain))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Plays) != 2 || res.Plays[0].Track != "Teardrop" {
		t.Fatalf("lastfm-to-csv: %+v", res.Plays)
	}
	if want := time.Date(2019, 3, 2, 9, 15, 0, 0, time.UTC); !res.Plays[0].StartedAt.Equal(want) {
		t.Fatalf("StartedAt = %s", res.Plays[0].StartedAt)
	}
}

func TestParseZip(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{
		"Spotify Extended Streaming History/Streaming_History_Audio_2024.json": extended,
		"Spotify Extended Streaming History/Streaming_History_Video_2024.json": `[]`,
		"Spotify Extended Streaming History/ReadMeFirst.pdf":                   "pdf",
		"__MACOSX/._Streaming_History_Audio_2024.json":                         "junk",
	} {
		w, _ := zw.Create(name)
		w.Write([]byte(body))
	}
	zw.Close()

	res, err := Parse("my_spotify_data.zip", buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 1 || len(res.Plays) != 1 {
		t.Fatalf("files=%d plays=%d", res.Files, len(res.Plays))
	}
}

func TestParseUnrecognized(t *testing.T) {
	for name, body := range map[string]string{
		"notes.txt":   "hello",
		"other.json":  `[{"foo":1}]`,
		"object.json": `{"foo":1}`,
		"short.csv":   "a,b\n",
	} {
		if _, err := Parse(name, []byte(body)); !errors.Is(err, ErrUnrecognized) {
			t.Errorf("%s: err = %v, want ErrUnrecognized", name, err)
		}
	}
}
