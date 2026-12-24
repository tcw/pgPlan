package design

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// These functions turn numbers into short, plain text.

func sayCount(n float64) string {
	switch {
	case n >= 999.5e9:
		return trim(n/1e12, 1) + " trillion"
	case n >= 999.5e6:
		return trim(n/1e9, 1) + " billion"
	case n >= 9.95e6:
		return trim(n/1e6, 0) + " million"
	case n >= 999_500:
		return trim(n/1e6, 1) + " million"
	}
	return thousands(n)
}

func thousands(n float64) string {
	s := strconv.FormatFloat(math.Max(0, math.Round(n)), 'f', 0, 64)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// trim formats with this many decimals and leaves out a last zero.
func trim(n float64, decimals int) string {
	s := strconv.FormatFloat(n, 'f', decimals, 64)
	if decimals > 0 {
		s = strings.TrimSuffix(s, "."+strings.Repeat("0", decimals))
	}
	return s
}

func sayRows(n float64) string {
	if math.Round(n) == 1 {
		return "1 row"
	}
	return sayCount(n) + " rows"
}

func sayMS(ms float64) string {
	switch {
	case ms < 0.95:
		return strconv.FormatFloat(math.Max(0.1, ms), 'f', 1, 64) + " ms"
	case ms < 999.5:
		return trim(ms, 0) + " ms"
	case ms < 9950:
		return trim(ms/1000, 1) + " s"
	case ms < 90_000:
		return trim(ms/1000, 0) + " s"
	case ms < 5.4e6:
		return trim(ms/60_000, 0) + " min"
	case ms < 1.3e8:
		return trim(ms/3.6e6, 0) + " hours"
	}
	return sayCount(ms/8.64e7) + " days"
}

func sayBytes(b float64) string {
	switch {
	case b >= 999.5e12:
		return trim(b/1e15, 1) + " PB"
	case b >= 999.5e9:
		return trim(b/1e12, 1) + " TB"
	case b >= 9.95e9:
		return trim(b/1e9, 0) + " GB"
	case b >= 999.5e6:
		return trim(b/1e9, 1) + " GB"
	case b >= 999_500:
		return trim(b/1e6, 0) + " MB"
	}
	return "under 1 MB"
}

// sayMB says a setting that is given in whole megabytes.
func sayMB(mb float64) string {
	if mb >= 1024 {
		return trim(mb/1024, 1) + " GB"
	}
	return trim(math.Max(1, mb), 0) + " MB"
}

func saySeconds(s float64) string {
	one := func(n float64, unit string, decimals int) string {
		t := trim(n, decimals)
		if t == "1" {
			return "1 " + unit
		}
		return t + " " + unit + "s"
	}
	switch {
	case s < 1:
		return "under a second"
	case s < 90:
		return one(s, "second", 0)
	case s < 5400:
		return one(s/60, "minute", 0)
	case s < 36_000:
		return one(s/3600, "hour", 1)
	case s < 129_600:
		return one(s/3600, "hour", 0)
	}
	return sayCount(s/86_400) + " days"
}

func sayRate(mb float64) string {
	switch {
	case mb >= 1000:
		return trim(mb/1000, 1) + " GB a second"
	case mb >= 1:
		return trim(mb, 0) + " MB a second"
	}
	return "under 1 MB a second"
}

func sayEvery(days float64) string {
	switch {
	case math.IsInf(days, 1):
		return "never"
	case days < 1.0/24:
		return "all the time"
	case days < 23.5/24:
		if h := math.Round(days * 24); h > 1 {
			return fmt.Sprintf("every %.0f hours", h)
		}
		return "every hour"
	case days < 1.5:
		return "every day"
	case days < 700:
		return fmt.Sprintf("every %.0f days", days)
	case days < 36_500:
		return fmt.Sprintf("every %.0f years", days/365)
	}
	return "almost never"
}

func sayShare(x float64) string {
	if x > 0 && x < 0.01 {
		return "under 1%"
	}
	return trim(x*100, 0) + "%"
}

func sayTimes(k float64) string {
	word := "bigger"
	if k < 1 {
		k, word = 1/k, "smaller"
	}
	if k < 9.95 {
		return trim(k, 1) + " times " + word
	}
	return thousands(k) + " times " + word
}

func sayDays(days float64) string {
	if days >= 365 {
		if y := trim(days/365, 1); y != "1" {
			return y + " years"
		}
		return "1 year"
	}
	if days >= 60 {
		return trim(days/30.4, 0) + " months"
	}
	return trim(days, 0) + " days"
}

func sayHours(h float64) string {
	if h == 0 {
		return "none"
	}
	if h == 168 {
		return "1 week"
	}
	if h == 24 {
		return "1 day"
	}
	if h > 24 {
		return trim(h/24, 0) + " days"
	}
	return saySeconds(h * 3600)
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func list(items []string) string {
	if len(items) < 3 {
		return strings.Join(items, " and ")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}
