package containermanager

import (
	"fmt"
	"strings"
)

// LabelPrivateImage names, on a container, the image otter made for it
// alone: a restored or cloned container runs on one. Removing the last
// container that uses it removes the image.
const LabelPrivateImage = "otter.private_image"

// PrivateImageRef returns the private image reference for a container key:
// localhost/otter/<key>:latest, with the key lowercased and every run of
// characters a repository name cannot hold turned into one "-".
func PrivateImageRef(key string) (string, error) {
	mapped := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		default:
			return '-'
		}
	}, key)

	// A repository path component is alphanumeric runs joined by ".", "_",
	// "__" or any run of "-"; any other separator run becomes "-".
	var name strings.Builder
	var sep strings.Builder
	for _, r := range mapped {
		if r == '.' || r == '_' || r == '-' {
			sep.WriteRune(r)
			continue
		}
		if name.Len() > 0 && sep.Len() > 0 {
			name.WriteString(joinSeparator(sep.String()))
		}
		sep.Reset()
		name.WriteRune(r)
	}
	if name.Len() == 0 {
		return "", fmt.Errorf("container key %q has no characters an image name can use", key)
	}
	return "localhost/otter/" + name.String() + ":latest", nil
}

func joinSeparator(sep string) string {
	if sep == "." || sep == "_" || sep == "__" || strings.Trim(sep, "-") == "" {
		return sep
	}
	return "-"
}
