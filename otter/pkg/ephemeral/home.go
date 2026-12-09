package ephemeral

import "path/filepath"

// homesDir is where ephemeral homes live, in otter's data directory.
const homesDir = "ephemeral"

// HomesRoot is the folder ephemeral homes live in: <data>/ephemeral.
func HomesRoot(dataDir string) string {
	return filepath.Join(dataDir, homesDir)
}

// HomeDir is the home otter dip gives a box: <data>/ephemeral/<name>.
func HomeDir(dataDir, name string) string {
	return filepath.Join(dataDir, homesDir, name)
}

// PolicyHome reports whether a policy may delete home: only a folder right
// under <data>/ephemeral, judged by where it really is. The caller still
// checks the folder's owner marker.
func PolicyHome(dataDir, home string) bool {
	if dataDir == "" || !filepath.IsAbs(home) {
		return false
	}
	root := resolve(filepath.Join(dataDir, homesDir))
	resolved := resolve(home)
	return filepath.Dir(resolved) == root && resolved != root
}

func resolve(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}
