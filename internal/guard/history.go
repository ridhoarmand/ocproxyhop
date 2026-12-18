package guard

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Record is one line of guard/history.jsonl: what happened on which address
// block. It feeds `ocproxyhop report`; nothing is sent anywhere.
type Record struct {
	TS       float64 `json:"ts"`
	Kind     string  `json:"kind"`             // probe, hop, global_pause
	Egress   string  `json:"egress,omitempty"` // /64 or IPv4 the event happened on
	Class    string  `json:"class,omitempty"`  // probe classification
	HTTP     int     `json:"http,omitempty"`
	BackAt   float64 `json:"back_at,omitempty"`
	Model    string  `json:"model,omitempty"`
	Trigger  string  `json:"trigger,omitempty"`
	OK       *bool   `json:"ok,omitempty"`
	NewEgr   string  `json:"new_egress,omitempty"`
	SwitchMS float64 `json:"switch_ms,omitempty"`
	Standby  bool    `json:"standby,omitempty"`
	Spare    bool    `json:"spare,omitempty"`
	// Reconnects is how many times the hop restarted an existing identity;
	// Registered means it had to sign up a new one.
	Reconnects int     `json:"reconnects,omitempty"`
	Registered bool    `json:"registered,omitempty"`
	ErrKind    string  `json:"error_kind,omitempty"`
	Reason     string  `json:"reason,omitempty"`
	PauseS     float64 `json:"pause_s,omitempty"`
}

// HistoryMaxBytes rotates history.jsonl to history.jsonl.1 past this size
// (about two weeks of a busy guard).
var HistoryMaxBytes int64 = 8 << 20

// HistoryPath is where the guard keeps its research log.
func HistoryPath(stateFile string) string {
	return filepath.Join(filepath.Dir(stateFile), "history.jsonl")
}

func (g *Guard) record(r Record) {
	if g.Cfg.StateFile == "" {
		return
	}
	if r.TS == 0 {
		r.TS = g.Now()
	}
	path := HistoryPath(g.Cfg.StateFile)
	if info, err := os.Stat(path); err == nil && info.Size() > HistoryMaxBytes {
		_ = os.Rename(path, path+".1")
	}
	data, err := json.Marshal(r)
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(append(data, '\n'))
	_ = f.Close()
}

// ReadHistory loads records newer than since from the rotated and current
// files, oldest first. Broken lines are skipped.
func ReadHistory(stateFile string, since float64) []Record {
	path := HistoryPath(stateFile)
	var out []Record
	for _, p := range []string{path + ".1", path} {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			var r Record
			if json.Unmarshal(sc.Bytes(), &r) == nil && r.TS >= since {
				out = append(out, r)
			}
		}
		f.Close()
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TS < out[j].TS })
	return out
}

// ---------------------------------------------------------------- report

func pct(n, d int) string {
	if d == 0 {
		return "-"
	}
	return fmt.Sprintf("%3.0f%%", 100*float64(n)/float64(d))
}

func quantile(v []float64, q float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64{}, v...)
	sort.Float64s(s)
	i := int(math.Round(q * float64(len(s)-1)))
	return s[i]
}

// pauseMinutes is the wall time covered by global-limit pauses, up to now.
// A user error during a pause re-probes and records a new pause that overlaps
// the old one, so the intervals are merged instead of summed.
func pauseMinutes(recs []Record, now float64) float64 {
	type span struct{ a, b float64 }
	var spans []span
	for _, r := range recs {
		if r.Kind == "global_pause" && r.PauseS > 0 {
			spans = append(spans, span{r.TS, math.Min(r.TS+r.PauseS, now)})
		}
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].a < spans[j].a })
	total, end := 0.0, math.Inf(-1)
	for _, s := range spans {
		if s.b <= end {
			continue
		}
		total += s.b - math.Max(s.a, end)
		end = s.b
	}
	return total / 60
}

// addrFamily is the first two groups of an IPv6 block ("2a09:bac5:"), or
// "IPv4" / "?".
func addrFamily(egress string) string {
	if egress == "" {
		return "?"
	}
	if !strings.Contains(egress, ":") {
		return "IPv4 "
	}
	p := strings.SplitN(egress, ":", 3)
	if len(p) < 3 {
		return egress
	}
	return p[0] + ":" + p[1] + ":"
}

// WriteReport prints a plain-text summary of the records. tz is the extra
// timezone shown next to UTC (for example WIB). now marks the end of the
// report: pauses are counted up to it and "Right now" is judged against it.
func WriteReport(w io.Writer, recs []Record, tz *time.Location, now float64) {
	if len(recs) == 0 {
		fmt.Fprintln(w, "No history yet. The guard writes guard/history.jsonl as it probes and hops.")
		return
	}
	first, last := recs[0].TS, recs[len(recs)-1].TS
	ft := func(ts float64) string { return time.Unix(int64(ts), 0).UTC().Format("2006-01-02 15:04 UTC") }
	fl := func(ts float64) string {
		s := ft(ts)
		if tz != nil {
			s += time.Unix(int64(ts), 0).In(tz).Format(" (15:04 MST)")
		}
		return s
	}
	fmt.Fprintf(w, "ocproxyhop report: %s -> %s (%.1f days)\n\n", ft(first), ft(last), (last-first)/86400)

	// Right now: the last probe and whether a global pause is running.
	var lastProbe, lastOK, pauseEnd float64
	lastClass := ""
	for _, r := range recs {
		switch r.Kind {
		case "probe":
			lastProbe, lastClass = r.TS, r.Class
			if r.Class == "ok" {
				lastOK = r.TS
			}
		case "global_pause":
			pauseEnd = r.TS + r.PauseS
		}
	}
	fmt.Fprintln(w, "Right now")
	if lastProbe > 0 {
		fmt.Fprintf(w, "  last test request %s: %s\n", fl(lastProbe), lastClass)
	}
	if lastOK > 0 {
		fmt.Fprintf(w, "  last working address seen %s\n", fl(lastOK))
	} else {
		fmt.Fprintln(w, "  no working address in this period")
	}
	if pauseEnd > now && lastClass != "ok" {
		fmt.Fprintf(w, "  global limit: hunt paused until about %s (one new address is still tried every few minutes)\n", fl(pauseEnd))
	}
	fmt.Fprintln(w)

	type blockStat struct{ probes, ok, limit int }
	blocks := map[string]*blockStat{}
	var probes, oks, limits, globals int
	var waits, switchMS, standbyMS, coldMS []float64
	var hops, hopOK, standbyHops, regHops, reconnects int
	type famStat struct{ probes, ok int }
	fams := map[string]*famStat{}
	byHour := map[int][3]int{} // probes, ok, limit
	for _, r := range recs {
		switch r.Kind {
		case "probe":
			probes++
			b := blocks[r.Egress]
			if b == nil {
				b = &blockStat{}
				blocks[r.Egress] = b
			}
			b.probes++
			fam := addrFamily(r.Egress)
			fs := fams[fam]
			if fs == nil {
				fs = &famStat{}
				fams[fam] = fs
			}
			fs.probes++
			if r.Class == "ok" {
				fs.ok++
			}
			h := time.Unix(int64(r.TS), 0).UTC().Hour()
			c := byHour[h]
			c[0]++
			switch r.Class {
			case "ok":
				oks++
				b.ok++
				c[1]++
			case "limit":
				limits++
				b.limit++
				c[2]++
				if r.BackAt > r.TS {
					waits = append(waits, (r.BackAt-r.TS)/60)
				}
			}
			byHour[h] = c
		case "hop":
			hops++
			reconnects += r.Reconnects
			if r.Registered {
				regHops++
			}
			if r.OK != nil && *r.OK {
				hopOK++
				if r.SwitchMS > 0 {
					switchMS = append(switchMS, r.SwitchMS)
					if r.Standby {
						standbyHops++
						standbyMS = append(standbyMS, r.SwitchMS)
					} else {
						coldMS = append(coldMS, r.SwitchMS)
					}
				}
			}
		case "global_pause":
			globals++
		}
	}

	fmt.Fprintln(w, "Test requests (probes)")
	fmt.Fprintf(w, "  total %d   ok %s   limited %s\n", probes, pct(oks, probes), pct(limits, probes))
	if len(waits) > 0 {
		fmt.Fprintf(w, "  quota back after a limit: median %.0f min, 90%% within %.0f min\n",
			quantile(waits, .5), quantile(waits, .9))
	}
	fmt.Fprintln(w)

	everOK := 0
	for _, b := range blocks {
		if b.ok > 0 {
			everOK++
		}
	}
	fmt.Fprintln(w, "Address blocks (/64 or IPv4)")
	fmt.Fprintf(w, "  seen %d   worked at least once %d   only ever limited %d\n",
		len(blocks), everOK, len(blocks)-everOK)
	type kv struct {
		k string
		v *blockStat
	}
	var list []kv
	for k, v := range blocks {
		if k != "" {
			list = append(list, kv{k, v})
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].v.probes != list[j].v.probes {
			return list[i].v.probes > list[j].v.probes
		}
		return list[i].k < list[j].k
	})
	for i, e := range list {
		if i == 8 {
			break
		}
		fmt.Fprintf(w, "  %-28s probes %3d  ok %s\n", e.k, e.v.probes, pct(e.v.ok, e.v.probes))
	}
	var famNames []string
	for k := range fams {
		famNames = append(famNames, k)
	}
	sort.Strings(famNames)
	fmt.Fprint(w, "  by pool:")
	for _, k := range famNames {
		fmt.Fprintf(w, "  %s* %d probes ok %s", k, fams[k].probes, strings.TrimSpace(pct(fams[k].ok, fams[k].probes)))
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w)

	fmt.Fprintln(w, "Address switches (hops)")
	fmt.Fprintf(w, "  total %d   ok %s   via hot standby %d   reconnects %d   new WARP sign-ups %d\n",
		hops, pct(hopOK, hops), standbyHops, reconnects, regHops)
	if len(switchMS) > 0 {
		fmt.Fprintf(w, "  switch time: median %.1f s", quantile(switchMS, .5)/1000)
		if len(standbyMS) > 0 {
			fmt.Fprintf(w, "   standby %.1f s", quantile(standbyMS, .5)/1000)
		}
		if len(coldMS) > 0 {
			fmt.Fprintf(w, "   cold start %.1f s", quantile(coldMS, .5)/1000)
		}
		fmt.Fprintln(w)
	}
	if globals > 0 {
		fmt.Fprintf(w, "  global limit pauses: %d, %.0f min paused in total\n", globals, pauseMinutes(recs, now))
	}
	fmt.Fprintln(w)

	label := "UTC"
	if tz != nil {
		label = "UTC / " + tz.String()
	}
	fmt.Fprintf(w, "By hour (%s): probes, ok, limited\n", label)
	for h := 0; h < 24; h++ {
		c, ok := byHour[h]
		if !ok {
			continue
		}
		local := ""
		if tz != nil {
			lt := time.Date(2000, 1, 1, h, 0, 0, 0, time.UTC).In(tz)
			local = fmt.Sprintf(" / %02d", lt.Hour())
		}
		bar := strings.Repeat("#", int(math.Round(10*float64(c[1])/float64(c[0]))))
		fmt.Fprintf(w, "  %02d%s  %4d  ok %s  limited %s  %s\n", h, local, c[0], pct(c[1], c[0]), pct(c[2], c[0]), bar)
	}
}
