package domain

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// TTLParseStatus classifies the outcome of parsing a human-entered verification timeout string.
type TTLParseStatus int

const (
	TTLParseOK TTLParseStatus = iota
	TTLParseInvalid
	TTLParseOutOfRange
)

var challengeTTLTokenRe = regexp.MustCompile(`(?i)^\s*(\d+(?:\.\d+)?)\s*(days?|d|天|hours?|hrs?|h|小时|小時|时|時|minutes?|mins?|m|分钟|分鐘|分|seconds?|secs?|s|秒)\s*`)

// ParseChallengeTTL parses human-friendly verification timeout expressions such as
// "30s", "2min", "5m", "1m30s", "1h", "2 分钟", "1小时30分", or reset keywords
// ("default", "reset", "默认", "預設").
//
// Valid numeric durations must fall within [MinChallengeTTLSec, MaxChallengeTTLSec].
func ParseChallengeTTL(raw string) (sec int, isReset bool, status TTLParseStatus) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false, TTLParseInvalid
	}
	switch strings.ToLower(s) {
	case "default", "reset", "默认", "預設", "恢复默认", "恢復預設":
		return 0, true, TTLParseOK
	}

	var total float64
	rest := s
	matched := 0
	for rest != "" {
		m := challengeTTLTokenRe.FindStringSubmatchIndex(rest)
		if m == nil || m[0] != 0 {
			return 0, false, TTLParseInvalid
		}
		numStr := rest[m[2]:m[3]]
		unit := strings.ToLower(rest[m[4]:m[5]])
		val, err := strconv.ParseFloat(numStr, 64)
		if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
			return 0, false, TTLParseOutOfRange
		}
		var mult float64
		switch unit {
		case "d", "day", "days", "天":
			mult = 86400
		case "h", "hr", "hrs", "hour", "hours", "小时", "小時", "时", "時":
			mult = 3600
		case "m", "min", "mins", "minute", "minutes", "分钟", "分鐘", "分":
			mult = 60
		case "s", "sec", "secs", "second", "seconds", "秒":
			mult = 1
		default:
			return 0, false, TTLParseInvalid
		}
		total += val * mult
		if math.IsInf(total, 0) || total > float64(MaxChallengeTTLSec)+0.5 {
			return 0, false, TTLParseOutOfRange
		}
		rest = rest[m[1]:]
		matched++
	}
	if matched == 0 {
		return 0, false, TTLParseInvalid
	}
	rounded := int(math.Round(total))
	if rounded < MinChallengeTTLSec || rounded > MaxChallengeTTLSec {
		return 0, false, TTLParseOutOfRange
	}
	return rounded, false, TTLParseOK
}
