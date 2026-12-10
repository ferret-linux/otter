// Package services installs the otter daemons as system services: it
// renders them for the host's init, keeps a record of what it wrote, and
// plans and applies installs and uninstalls.
package services

import (
	"bytes"
	"embed"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"text/template"
)

// Init is a supervisor otter can install the daemons under.
type Init string

// The supported inits: each restarts a daemon whenever it exits.
const (
	Systemd Init = "systemd"
	OpenRC  Init = "openrc"
	Runit   Init = "runit"
	Dinit   Init = "dinit"
)

// Auto asks for the host's active init in place of an Init.
const Auto = "auto"

// Inits are the supported inits, in the order otter documents them.
func Inits() []Init { return []Init{Systemd, OpenRC, Runit, Dinit} }

// SystemService is the system daemon's service name.
const SystemService = "otter-daemon"

// env runs a daemon with the environment its service sets. Every
// supported host has it at this path.
const env = "/usr/bin/env"

//go:embed templates/*.tmpl
var templateFiles embed.FS

//nolint:gochecknoglobals // parsed once from the embedded files, never changed
var templates = template.Must(template.New("").Funcs(template.FuncMap{
	"sd": systemdQuote, "sdx": systemdExecQuote, "sh": shellQuote, "dq": dinitQuote,
}).ParseFS(templateFiles, "templates/*.tmpl"))

// Unit is one daemon to run as a service: the system daemon when Account
// is empty, otherwise the account's user daemon.
type Unit struct {
	Account    string
	Home       string
	Executable string
	// Path is the daemon's PATH: the engines' folders found at install
	// time, then the usual system folders.
	Path string
}

// File is a file a service is made of.
type File struct {
	Path string
	Mode uint32
	Data []byte
}

// ServiceName is the unit's service name. On systemd a user daemon is an
// instance of the otter-daemon@ template.
func (u Unit) ServiceName(init Init) string {
	switch {
	case u.Account == "":
		return SystemService
	case init == Systemd:
		return SystemService + "@" + u.Account
	default:
		return SystemService + "." + u.Account
	}
}

// Render returns the files of the unit's service under the init's service
// folder dir.
func Render(init Init, dir string, u Unit) ([]File, error) {
	if !path.IsAbs(u.Executable) {
		return nil, fmt.Errorf("the daemon's executable %q is not an absolute path", u.Executable)
	}
	if u.Account != "" && u.Home == "" {
		return nil, errors.New("the user daemon's service needs the account's home")
	}
	for _, s := range []string{u.Account, u.Home, u.Executable, u.Path} {
		if strings.ContainsAny(s, "\n\x00") {
			return nil, fmt.Errorf("%q can't be written into a service", s)
		}
	}
	name := u.ServiceName(init)
	data := renderData{Unit: u, Env: env, Description: "Otter system daemon", Logger: "logger -t " + name,
		LogFile: "/var/log/" + name + ".log", LogDir: "/var/log/" + name}
	if u.Account != "" {
		data.Description = "Otter user daemon for " + u.Account
	}
	args := daemonArgs(u)
	quoted := make([]string, len(args))
	dinit := make([]string, len(args))
	for i, arg := range args {
		quoted[i], dinit[i] = shellQuote(arg), dinitQuote(arg)
	}
	data.Args, data.DinitArgs = strings.Join(quoted, " "), strings.Join(dinit, " ")
	switch init {
	case Systemd:
		if u.Account == "" {
			return renderFiles(data, file{path.Join(dir, name+".service"), 0o644, "systemd-system.tmpl"})
		}
		return renderFiles(data, file{path.Join(dir, name+".service"), 0o644, "systemd-user.tmpl"})
	case OpenRC:
		return renderFiles(data, file{path.Join(dir, name), 0o755, "openrc.tmpl"})
	case Runit:
		return renderFiles(data, file{path.Join(dir, name, "run"), 0o755, "runit-run.tmpl"},
			file{path.Join(dir, name, "log", "run"), 0o755, "runit-log.tmpl"})
	case Dinit:
		return renderFiles(data, file{path.Join(dir, name), 0o644, "dinit.tmpl"})
	}
	return nil, fmt.Errorf("unsupported init %q", init)
}

type renderData struct {
	Unit        Unit
	Env         string
	Description string
	// Args are env's arguments, shell-quoted; DinitArgs the same in
	// dinit's quoting.
	Args, DinitArgs string
	// Logger takes OpenRC's output, LogFile dinit's; runit's svlogd keeps
	// LogDir.
	Logger  string
	LogFile string
	LogDir  string
}

type file struct {
	path     string
	mode     uint32
	template string
}

func renderFiles(data renderData, files ...file) ([]File, error) {
	out := make([]File, 0, len(files))
	for _, f := range files {
		var buf bytes.Buffer
		if err := templates.ExecuteTemplate(&buf, f.template, data); err != nil {
			return nil, fmt.Errorf("render %s: %w", f.path, err)
		}
		out = append(out, File{Path: f.path, Mode: f.mode, Data: buf.Bytes()})
	}
	return out, nil
}

// runs says what the unit's service runs, and as whom.
func runs(u Unit) string {
	words := []string{env}
	for _, arg := range daemonArgs(u) {
		words = append(words, shellQuote(arg))
	}
	line := "runs " + strings.Join(words, " ")
	if u.Account != "" {
		line += " as " + u.Account
	}
	return line
}

// daemonArgs are env's arguments outside systemd: what a login would
// set, then the daemon's command line.
func daemonArgs(u Unit) []string {
	var args []string
	if u.Account != "" {
		args = append(args, "HOME="+u.Home, "USER="+u.Account, "LOGNAME="+u.Account)
	}
	args = append(args, "PATH="+u.Path, u.Executable, "daemon", "run")
	if u.Account == "" {
		args = append(args, "--system")
	}
	return args
}

// systemdQuote quotes s as one word of a systemd setting: specifiers are
// escaped as %%.
func systemdQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "\n", `\n`)
	return `"` + r.Replace(s) + `"`
}

// systemdExecQuote quotes s as one word of ExecStart=, which also expands
// $ variables. It quotes an argument: systemd refuses an executable path
// with a quote or backslash, so the services start otter through env.
func systemdExecQuote(s string) string {
	return systemdQuote(strings.ReplaceAll(s, "$", "$$"))
}

// plainWord matches a word that means the same quoted or not, in a shell
// and in dinit.
var plainWord = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellQuote quotes s as one word of a POSIX shell command.
func shellQuote(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// dinitQuote quotes s as one word of a dinit setting.
func dinitQuote(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	return `"` + r.Replace(s) + `"`
}
