package memfree

import "testing"

func TestParseMeminfo(t *testing.T) {
	for _, c := range []struct {
		in   string
		want int
		ok   bool
	}{
		{"MemTotal:       1000 kB\nMemFree: 1 kB\nMemAvailable:    250 kB\n", 25, true},
		{"MemTotal: 1000 kB\n", 0, false}, // MemAvailable が無ければ読めない
		{"", 0, false},
		{"MemTotal: 10 kB\nMemAvailable: 20 kB\n", 0, false},
	} {
		got, ok := parseMeminfo(c.in)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("parseMeminfo(%q) = %d,%v want %d,%v", c.in, got, ok, c.want, c.ok)
		}
	}
}
