package domain

import "testing"

func TestParseChallengeTTL(t *testing.T) {
	validCases := []struct {
		raw  string
		want int
	}{
		{"30s", 30},
		{"30S", 30},
		{"45sec", 45},
		{"90 seconds", 90},
		{"30秒", 30},
		{"2m", 120},
		{"2min", 120},
		{"2MIN", 120},
		{"2 mins", 120},
		{"2 minutes", 120},
		{"2分钟", 120},
		{"2分鐘", 120},
		{"2分", 120},
		{"1m30s", 90},
		{"1min 30sec", 90},
		{"1分30秒", 90},
		{"1.5m", 90},
		{"1.5min", 90},
		{"1h", 3600},
		{"1hr", 3600},
		{"1 hour", 3600},
		{"1小时30分", 5400},
		{"1小時30分鐘", 5400},
		{"24h", 86400},
		{"1d", 86400},
		{"1 day", 86400},
		{"1天", 86400},
	}
	for _, tc := range validCases {
		sec, isReset, status := ParseChallengeTTL(tc.raw)
		if status != TTLParseOK || isReset || sec != tc.want {
			t.Errorf("ParseChallengeTTL(%q) = (%d, %v, %v), want (%d, false, OK)", tc.raw, sec, isReset, status, tc.want)
		}
	}

	resetCases := []string{"default", "DEFAULT", "reset", "默认", "預設", "恢复默认", "恢復預設"}
	for _, raw := range resetCases {
		sec, isReset, status := ParseChallengeTTL(raw)
		if status != TTLParseOK || !isReset || sec != 0 {
			t.Errorf("ParseChallengeTTL(%q) = (%d, %v, %v), want (0, true, OK)", raw, sec, isReset, status)
		}
	}

	rangeCases := []string{"0s", "10s", "29s", "0.4m", "25h", "2d", "999999999999999999d"}
	for _, raw := range rangeCases {
		_, _, status := ParseChallengeTTL(raw)
		if status != TTLParseOutOfRange {
			t.Errorf("ParseChallengeTTL(%q) status = %v, want OutOfRange", raw, status)
		}
	}

	invalidCases := []string{"", "   ", "120", "-30s", "abc", "2minx", "30ms", "min", "1m - 10s"}
	for _, raw := range invalidCases {
		_, _, status := ParseChallengeTTL(raw)
		if status != TTLParseInvalid {
			t.Errorf("ParseChallengeTTL(%q) status = %v, want Invalid", raw, status)
		}
	}
}
