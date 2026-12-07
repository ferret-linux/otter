package config

import "strings"

// MaxHostnameLength is the longest host name Linux accepts (HOST_NAME_MAX).
const MaxHostnameLength = 64

// ValidHostname reports whether name is a host name that every engine and the
// backup format accept: dot-separated RFC 1123 labels of ASCII letters, digits
// and '-', none empty or longer than 63 bytes or starting or ending with '-',
// and at most MaxHostnameLength bytes in total.
func ValidHostname(name string) bool {
	if name == "" || len(name) > MaxHostnameLength {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := range len(label) {
			c := label[i]
			if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' {
				continue
			}
			return false
		}
	}
	return true
}

// HostnameLabel turns an arbitrary name, such as a container name, into one
// valid host name label: lower case, with every other character replaced by
// '-'. It returns "otter" when nothing usable is left.
func HostnameLabel(name string) string {
	raw := []byte(strings.ToLower(name))
	for i, c := range raw {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			continue
		}
		raw[i] = '-'
	}
	label := strings.Trim(string(raw), "-")
	if len(label) > 63 {
		label = strings.Trim(label[:63], "-")
	}
	if label == "" {
		return "otter"
	}
	return label
}
