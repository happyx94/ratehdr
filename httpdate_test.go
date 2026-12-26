package ratehdr

import (
	"net/http"
	"testing"
	"time"
)

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestRFC850TwoDigitYear(t *testing.T) {
	now := at(t, "2026-12-22T02:15:00Z")
	cases := []struct {
		in   string
		want string // "" means no date
	}{
		{"Tuesday, 22-Dec-26 02:16:00 GMT", "2026-12-22T02:16:00Z"},
		{"Sunday, 06-Nov-94 08:49:37 GMT", "1994-11-06T08:49:37Z"},
		{"Friday, 01-Jan-27 00:00:00 GMT", "2027-01-01T00:00:00Z"},
		{"Monday, 01-Jan-70 00:00:00 GMT", "2070-01-01T00:00:00Z"},  // http.ParseTime says 1970
		{"Tuesday, 22-Dec-76 02:15:00 GMT", "2076-12-22T02:15:00Z"}, // exactly 50 years ahead
		{"Tuesday, 22-Dec-76 02:15:01 GMT", "1976-12-22T02:15:01Z"}, // one second past that
		{"Saturday, 01-Jan-77 00:00:00 GMT", "1977-01-01T00:00:00Z"},
		{"Monday, 29-Feb-00 00:00:00 GMT", "2000-02-29T00:00:00Z"},
		{"Monday, 30-Feb-00 00:00:00 GMT", ""},
	}
	for _, c := range cases {
		got, ok := parseHTTPDate(c.in, now)
		checkDate(t, c.in, got, ok, c.want)
	}

	// Across a century: in 2099, "01" is 2101 and "50" is 2050.
	late := at(t, "2099-06-01T00:00:00Z")
	for in, want := range map[string]string{
		"Saturday, 01-Jan-01 00:00:00 GMT": "2101-01-01T00:00:00Z",
		"Saturday, 01-Jan-50 00:00:00 GMT": "2050-01-01T00:00:00Z",
		// 2048 is more than 50 years back, so "48" is 2148.
		"Saturday, 29-Feb-48 00:00:00 GMT": "2148-02-29T00:00:00Z",
		// The other two forms keep their four-digit year whatever now is.
		"Sun, 06 Nov 1994 08:49:37 GMT": "1994-11-06T08:49:37Z",
		"Sun Nov  6 08:49:37 1994":      "1994-11-06T08:49:37Z",
	} {
		got, ok := parseHTTPDate(in, late)
		checkDate(t, in, got, ok, want)
	}
}

func TestRFC850LeapDayAndExtremeNow(t *testing.T) {
	leap := at(t, "2028-02-29T12:00:00Z")
	got, ok := parseHTTPDate("Tuesday, 29-Feb-78 12:00:00 GMT", leap) // 2078 has no 29 Feb
	checkDate(t, "29-Feb-78", got, ok, "")
	got, ok = parseHTTPDate("Monday, 28-Feb-78 12:00:00 GMT", leap)
	checkDate(t, "28-Feb-78", got, ok, "2078-02-28T12:00:00Z")

	// A now far outside any real clock skips the date instead of misbehaving.
	for _, now := range []time.Time{
		time.Date(maxYear, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Date(-maxYear, 1, 1, 0, 0, 0, 0, time.UTC),
		time.Unix(1<<62, 0),
	} {
		got, ok := parseHTTPDate("Sunday, 06-Nov-94 08:49:37 GMT", now)
		checkDate(t, now.String(), got, ok, "")
		info := Parse(http.Header{"Retry-After": {"Sunday, 06-Nov-94 08:49:37 GMT"}}, now)
		if info.HasRetryAfter {
			t.Errorf("now %v: unexpected Retry-After %v", now, info.RetryAfter)
		}
	}
}

func TestRFC850UsesNow(t *testing.T) {
	now := at(t, "2026-12-22T02:15:00Z")
	info := Parse(http.Header{"Retry-After": {"Tuesday, 22-Dec-26 02:15:30 GMT"}}, now)
	if !info.HasRetryAfter || info.RetryAfter != 30*time.Second {
		t.Errorf("Retry-After = %v, %v; want 30s", info.RetryAfter, info.HasRetryAfter)
	}
	got, ok := parseReset("Wednesday, 01-Jan-70 00:00:00 GMT", now)
	checkDate(t, "reset", got, ok, "2070-01-01T00:00:00Z")
}

func TestHTTPDateMatchesStdlib(t *testing.T) {
	// When the RFC 9110 year is the one http.ParseTime picks, both must agree,
	// down to the location. Run under a non-UTC time.Local so zone names it
	// knows (PST, GMT in London) take the Local path.
	for _, name := range []string{"UTC", "Europe/London", "America/Los_Angeles"} {
		withLocal(t, name, func() { matchesStdlib(t) })
	}
}

func matchesStdlib(t *testing.T) {
	now := at(t, "2026-12-22T02:15:00Z")
	for _, in := range []string{
		"Sun, 06 Nov 1994 08:49:37 GMT",
		"Sun Nov  6 08:49:37 1994",
		"Sunday, 06-Nov-94 08:49:37 GMT",
		"Sunday, 06-Nov-94 08:49:37 PST",
		"Sunday, 01-Nov-26 01:30:00 PST",
		"Sunday, 06-Nov-94 08:49:37.5 GMT",
		"Sun, 06 Nov 1994 08:49:37 UTC",
		"Sun, 31 Feb 1994 08:49:37 GMT",
		"Sunday, 06-Nov-1994 08:49:37 GMT",
		"garbage",
		"",
	} {
		want, werr := http.ParseTime(in)
		got, ok := parseHTTPDate(in, now)
		if ok != (werr == nil) || (ok && (!got.Equal(want) || got.Location().String() != want.Location().String() || got.Format("MST -0700") != want.Format("MST -0700"))) {
			t.Errorf("%q: got %v %v, http.ParseTime %v %v", in, got, ok, want, werr)
		}
	}
}

func TestRFC850UnderLocalZone(t *testing.T) {
	// London was on BST all of 1970, so rebuilding 2070 in time.Local used to
	// land an hour off.
	withLocal(t, "Europe/London", func() {
		now := at(t, "2026-12-22T02:15:00Z")
		got, ok := parseHTTPDate("Monday, 01-Jan-70 00:00:00 GMT", now)
		checkDate(t, "01-Jan-70 in London", got, ok, "2070-01-01T00:00:00Z")
		info := Parse(http.Header{"Retry-After": {"Tuesday, 22-Dec-26 02:15:30 GMT"}}, now)
		if info.RetryAfter != 30*time.Second {
			t.Errorf("Retry-After = %v, want 30s", info.RetryAfter)
		}
	})
}

func withLocal(t *testing.T, name string, f func()) {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Skipf("no zone data for %s: %v", name, err)
	}
	old := time.Local
	time.Local = loc
	defer func() { time.Local = old }()
	f()
}

func checkDate(t *testing.T, name string, got time.Time, ok bool, want string) {
	t.Helper()
	if want == "" {
		if ok {
			t.Errorf("%s: got %v, want no date", name, got)
		}
		return
	}
	if !ok || !got.Equal(at(t, want)) {
		t.Errorf("%s: got %v %v, want %s", name, got, ok, want)
	}
}
