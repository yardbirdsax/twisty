package update

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

func renderUpdateReport(w io.Writer, rep UpdateReport, opts UpdateOptions) {
	anyChanged, anyUpdated := false, false
	for _, s := range rep.Services {
		fmt.Fprintf(w, "%s: %s", s.Service, s.Outcome)
		if s.Detail != "" {
			fmt.Fprintf(w, " (%s)", s.Detail)
		}
		fmt.Fprintln(w)
		if len(s.Timings) > 0 {
			fmt.Fprintf(w, "  timings: %s\n", formatTimings(s.Timings))
		}
		for _, r := range s.Regions {
			verdict := "unchanged"
			if r.Changed {
				verdict = "changed (" + r.Reason + ")"
			}
			if r.Err != nil {
				verdict = "error: " + r.Err.Error()
			}
			fmt.Fprintf(w, "  %-40s %s", r.Region, verdict)
			if r.HasDataAge {
				fmt.Fprintf(w, ", data age %s", formatAge(r.DataAge))
			}
			if r.FallbackDate != "" {
				fmt.Fprintf(w, " [warning: today's extract is not published yet; checked the %s extract]", r.FallbackDate)
			}
			fmt.Fprintln(w)
		}
		if s.Outcome == OutcomeChanged {
			anyChanged = true
		}
		if s.Outcome == OutcomeUpdated {
			anyUpdated = true
		}
	}
	renderPreflight(w, rep.Preflight)
	switch {
	case opts.DryRun:
		fmt.Fprintln(w, "dry run: nothing was modified")
	case !anyChanged && !anyUpdated && !rep.Failed():
		fmt.Fprintln(w, "Nothing to update.")
	}
}

// formatTimings renders stage timings as e.g. "download 1.5s, build 1m30s".
func formatTimings(ts []StageTiming) string {
	parts := make([]string, len(ts))
	for i, t := range ts {
		d := t.Duration.Round(time.Millisecond)
		switch {
		case d >= time.Minute:
			d = t.Duration.Round(time.Second)
		case d >= time.Second:
			d = t.Duration.Round(100 * time.Millisecond)
		}
		parts[i] = fmt.Sprintf("%s %s", t.Stage, d)
	}
	return strings.Join(parts, ", ")
}

// formatAge renders a duration as e.g. "1d12h" or "5h".
func formatAge(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	hours := int(d.Hours())
	if hours >= 24 {
		return strconv.Itoa(hours/24) + "d" + strconv.Itoa(hours%24) + "h"
	}
	return strconv.Itoa(hours) + "h"
}
