package logx

import (
	"bytes"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

func TestLineOrder(t *testing.T) {
	got := string(Line(map[string]any{"z": 1, "event": "hop", "ts": "T", "a": "x", "level": "info"}))
	want := `{"ts":"T","level":"info","event":"hop","a":"x","z":1}`
	if got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestEventStampAndTZ(t *testing.T) {
	old := time.Local
	defer func() { time.Local = old }()
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		t.Skip(err)
	}
	time.Local = loc
	var buf bytes.Buffer
	Out = &buf
	Event("warn", "", "probe", "ts", 123.0, "model", "m", "back_at", 1797523855.2, "n_at", 5)
	s := buf.String()
	if !strings.HasPrefix(s, `{"ts":"`) || !strings.Contains(s, ` WIB","level":"warn","event":"probe","back_at":"2026-12-17 23:10:55 WIB","model":"m","n_at":5}`) {
		t.Fatalf("line %s", s)
	}
	if got := StampUnix(1797523855); got != "2026-12-17 23:10:55 WIB" {
		t.Fatalf("stamp %s", got)
	}
}
