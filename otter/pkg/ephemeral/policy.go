// Package ephemeral holds the rules for boxes that remove themselves: their
// removal policies, the marker that makes a box ephemeral, the decision to
// remove one, and the names and homes otter dip gives them.
package ephemeral

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Policy kinds.
const (
	KindExit = "exit"
	KindStop = "stop"
	KindBoot = "boot"
	KindRuns = "runs"
	KindIdle = "idle"
)

// DefaultPolicy is the policy when neither --rm-policy nor the
// ephemeral.default-policy setting names one.
const DefaultPolicy = KindExit

// MinIdle is the shortest idle policy.
const MinIdle = time.Minute

const day = 24 * time.Hour

// Policy is when an ephemeral box is removed.
type Policy struct {
	Kind string
	// Runs is the session count for KindRuns.
	Runs int
	// Idle is how long no session may be open for KindIdle.
	Idle time.Duration
}

var daysPrefix = regexp.MustCompile(`^([0-9]+)d(.*)$`)

// PolicyHelp lists the policy forms, for error messages.
const PolicyHelp = "exit, stop, boot, runs:N or idle:DURATION (like 30m, 12h, 2d)"

// ParsePolicy reads exit, stop, boot, runs:N (N >= 1) or idle:DURATION, a
// Go duration that may start with days (2d, 1d12h), at least 1m.
func ParsePolicy(s string) (Policy, error) {
	kind, arg, hasArg := strings.Cut(s, ":")
	switch kind {
	case KindExit, KindStop, KindBoot:
		if hasArg {
			return Policy{}, fmt.Errorf("invalid policy %q: %s takes no value", s, kind)
		}
		return Policy{Kind: kind}, nil
	case KindRuns:
		n, err := strconv.Atoi(arg)
		if !hasArg || err != nil || n < 1 {
			return Policy{}, fmt.Errorf("invalid policy %q: runs needs a count of 1 or more (runs:3)", s)
		}
		return Policy{Kind: KindRuns, Runs: n}, nil
	case KindIdle:
		d, err := parseDuration(arg)
		if !hasArg || err != nil {
			return Policy{}, fmt.Errorf("invalid policy %q: idle needs a duration (idle:30m, idle:2d)", s)
		}
		if d < MinIdle {
			return Policy{}, fmt.Errorf("invalid policy %q: idle must be at least 1m", s)
		}
		return Policy{Kind: KindIdle, Idle: d}, nil
	}
	return Policy{}, fmt.Errorf("invalid policy %q, expected %s", s, PolicyHelp)
}

func parseDuration(s string) (time.Duration, error) {
	var total time.Duration
	if m := daysPrefix.FindStringSubmatch(s); m != nil {
		days, err := strconv.Atoi(m[1])
		if err != nil {
			return 0, fmt.Errorf("days: %w", err)
		}
		total = time.Duration(days) * day
		s = m[2]
		if s == "" {
			return total, nil
		}
	}
	if s == "" || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
		return 0, errors.New("not a duration")
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("duration: %w", err)
	}
	return total + d, nil
}

// String is the policy as ParsePolicy reads it.
func (p Policy) String() string {
	switch p.Kind {
	case KindRuns:
		return fmt.Sprintf("runs:%d", p.Runs)
	case KindIdle:
		return "idle:" + FormatDuration(p.Idle)
	}
	return p.Kind
}

// MarshalJSON encodes the policy as a string, the form String writes.
func (p Policy) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(p.String())
	if err != nil {
		return nil, fmt.Errorf("encode policy: %w", err)
	}
	return data, nil
}

// UnmarshalJSON decodes a policy string as ParsePolicy reads it.
func (p *Policy) UnmarshalJSON(data []byte) error {
	var text string
	if err := json.Unmarshal(data, &text); err != nil {
		return fmt.Errorf("decode policy: %w", err)
	}
	policy, err := ParsePolicy(text)
	if err != nil {
		return err
	}
	*p = policy
	return nil
}

// Describe says when the policy removes a box.
func (p Policy) Describe() string {
	switch p.Kind {
	case KindExit:
		return "when its last open session ends"
	case KindStop:
		return "when it stops"
	case KindBoot:
		return "when the host reboots"
	case KindRuns:
		return "when its " + ordinal(p.Runs) + " session ends"
	case KindIdle:
		return "after " + FormatDuration(p.Idle) + " with no open session"
	}
	return p.Kind
}

// ordinal writes 1st, 2nd, 3rd, 4th, 11th, 22nd.
func ordinal(n int) string {
	suffix := "th"
	if n%100 < 11 || n%100 > 13 {
		switch n % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return fmt.Sprintf("%d%s", n, suffix)
}

// FormatDuration writes a duration in days, hours, minutes and seconds,
// leaving out the parts that are zero: 2d, 1d12h, 1h30m, 0m.
func FormatDuration(d time.Duration) string {
	var b strings.Builder
	for _, unit := range []struct {
		size time.Duration
		name string
	}{{day, "d"}, {time.Hour, "h"}, {time.Minute, "m"}, {time.Second, "s"}} {
		if n := int64(d / unit.size); n > 0 {
			fmt.Fprintf(&b, "%d%s", n, unit.name)
			d %= unit.size
		}
	}
	if b.Len() == 0 {
		return "0m"
	}
	return b.String()
}
