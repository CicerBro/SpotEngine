package spotnet

import (
	"net/mail"
	"strconv"
	"strings"
	"time"
)

var legacyZoneOffsets = map[string]int{
	"EST": -5, "EDT": -4,
	"CST": -6, "CDT": -5,
	"MST": -7, "MDT": -6,
	"PST": -8, "PDT": -7,
	"WET": 0, "WEST": 1,
	"CET": 1, "CEST": 2,
	"EET": 2, "EEST": 3,
	"GMT": 0, "UTC": 0, "UT": 0, "BST": 1,
}

var legacyDateLayouts = []string{
	time.RFC3339,
	"2006-01-02 15:04:05 -0700",
	"2006-01-02 15:04:05",
	time.DateOnly,
	"Mon, 2 Jan 2006 15:04:05 -07:00",
	"2 Jan 2006 15:04:05 -07:00",
	"2 Jan 2006 15:04:05",
	"Mon, 2 Jan 2006 15:04:05",
	"Monday, 02-Jan-06 15:04:05 MST",
	time.UnixDate,
	time.RubyDate,
	time.ANSIC,
}

func postingDate(raw string, now time.Time) time.Time {
	raw = strings.TrimSpace(raw)
	date, err := mail.ParseDate(raw)
	if err != nil {
		for _, layout := range legacyDateLayouts {
			date, err = time.Parse(layout, raw)
			if err == nil {
				break
			}
		}
	}
	if err != nil || date.Year() < 1 || date.Year() > 9999 {
		return now
	}
	if zone, offset := date.Zone(); zone != "" {
		hours, known := legacyZoneOffsets[zone]
		if !known && offset == 0 {
			return now
		}
		if known {
			// time.Parse uses an arbitrary zero offset for an unknown zone
			// abbreviation. Interpret legacy NNTP zones consistently.
			date = date.Add(time.Duration(offset-hours*3600) * time.Second)
		}
	}
	if date.After(now.Add(maxFutureOffset)) {
		return now
	}
	return date.UTC().Truncate(time.Second)
}

func unixPostingTime(raw string) time.Time {
	seconds, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || seconds < -62135596800 || seconds > 253402300799 {
		return time.Time{}
	}
	return time.Unix(seconds, 0).UTC()
}
