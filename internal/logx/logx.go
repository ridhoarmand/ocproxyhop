// Package logx writes the one-line JSON log events of the guard and egress.
//
// Unix times in fields named "*_at" (such as back_at) are printed the same way.
//
// Lines start with the time, level, component and event so they read well in
// `docker logs`; the other fields follow in name order. The time is shown in
// the container's TZ (for example TZ=Asia/Jakarta gives "... WIB"), UTC when
// TZ is not set.
package logx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Out is where lines go; tests may replace it.
var Out io.Writer = os.Stdout

var mu sync.Mutex

// Stamp formats t for people: "2006-01-02 15:04:05 WIB".
func Stamp(t time.Time) string {
	return t.In(time.Local).Format("2006-01-02 15:04:05 MST")
}

// StampUnix is Stamp for a Unix time in seconds (0 gives "").
func StampUnix(sec float64) string {
	if sec <= 0 {
		return ""
	}
	return Stamp(time.Unix(0, int64(sec*1e9)))
}

// readable turns Unix times in "*_at" fields (back_at, until_at, ...) into
// stamps; everything else is kept as is.
func readable(k string, v any) any {
	if !strings.HasSuffix(k, "_at") {
		return v
	}
	var sec float64
	switch n := v.(type) {
	case float64:
		sec = n
	case int64:
		sec = float64(n)
	case int:
		sec = float64(n)
	default:
		return v
	}
	if sec < 1e9 {
		return v
	}
	return StampUnix(sec)
}

var head = []string{"ts", "level", "component", "event"}

// Line encodes rec with the head keys first.
func Line(rec map[string]any) []byte {
	var b bytes.Buffer
	b.WriteByte('{')
	n := 0
	put := func(k string, v any) {
		data, err := json.Marshal(v)
		if err != nil {
			data, _ = json.Marshal(fmt.Sprint(v))
		}
		if n > 0 {
			b.WriteByte(',')
		}
		kd, _ := json.Marshal(k)
		b.Write(kd)
		b.WriteByte(':')
		b.Write(data)
		n++
	}
	seen := map[string]bool{}
	for _, k := range head {
		if v, ok := rec[k]; ok {
			put(k, v)
			seen[k] = true
		}
	}
	rest := make([]string, 0, len(rec))
	for k := range rec {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		put(k, rec[k])
	}
	b.WriteByte('}')
	return b.Bytes()
}

// Event prints one line. kv are key/value pairs; a "ts" in kv is ignored so
// the line time is always when it was written.
func Event(level, component, event string, kv ...any) {
	rec := map[string]any{"event": event}
	for i := 0; i+1 < len(kv); i += 2 {
		if k, ok := kv[i].(string); ok && k != "ts" {
			rec[k] = readable(k, kv[i+1])
		}
	}
	if level != "" {
		rec["level"] = level
	}
	if component != "" {
		rec["component"] = component
	}
	rec["ts"] = Stamp(time.Now())
	line := Line(rec)
	mu.Lock()
	defer mu.Unlock()
	Out.Write(append(line, '\n'))
}
