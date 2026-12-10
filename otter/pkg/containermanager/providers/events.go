package providers

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
)

// idFilters are the ps filters for boxes with these IDs; every engine
// lists a box matching any of them.
func idFilters(ids []string) []string {
	filters := make([]string, 0, 2*len(ids))
	for _, id := range ids {
		filters = append(filters, "--filter", "id="+id)
	}
	return filters
}

func (p *Podman) Events(ctx context.Context, seen func(string)) error {
	return p.events(ctx, []string{formatFlag, jsonFormat, "--filter", "type=container"}, seen)
}

func (d *Docker) Events(ctx context.Context, seen func(string)) error {
	return d.events(ctx, []string{formatFlag, jsonLines, "--filter", "type=container"}, seen)
}

// Events follows nerdctl's containerd events: nerdctl filters them by
// neither type nor topic, so events without a box are skipped.
func (n *Nerdctl) Events(ctx context.Context, seen func(string)) error {
	return n.events(ctx, []string{formatFlag, jsonLines}, seen)
}

// events runs the engine's event stream, with these options, until ctx
// ends or the engine closes it, calling seen with each event's box ID.
func (e *engine) events(ctx context.Context, options []string, seen func(string)) error {
	args := append([]string{"events"}, options...)
	command := e.binary
	if e.escalates() {
		args = append([]string{command}, args...)
		command = e.sudoCommand
	}
	cmd := exec.CommandContext(ctx, command, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("follow %s events: %w", e.binary, err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("follow %s events: %w", e.binary, err)
	}
	lines := bufio.NewScanner(stdout)
	lines.Buffer(make([]byte, 64<<10), 1<<20)
	for lines.Scan() {
		if id := EventBoxID(lines.Bytes()); id != "" {
			seen(id)
		}
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return ctx.Err() //nolint:wrapcheck // the caller's own cancellation
	}
	if detail := strings.TrimSpace(stderr.String()); detail != "" {
		return fmt.Errorf("%s events: %s", e.binary, detail)
	}
	if err != nil {
		return fmt.Errorf("%s events: %w", e.binary, err)
	}
	return fmt.Errorf("%s closed its event stream", e.binary)
}

// EventBoxID is the full ID of the box an engine event is about, empty
// when it is about none: podman's ID, docker's Actor.ID, or the id or
// container_id inside nerdctl's Event.
func EventBoxID(line []byte) string {
	var event struct {
		ID    string `json:"ID"`
		Actor struct {
			ID string `json:"ID"`
		} `json:"Actor"`
		Topic string `json:"Topic"`
		Event string `json:"Event"`
	}
	if json.Unmarshal(line, &event) != nil {
		return ""
	}
	switch {
	case event.ID != "":
		return event.ID
	case event.Actor.ID != "":
		return event.Actor.ID
	case strings.HasPrefix(event.Topic, "/containers/") || strings.HasPrefix(event.Topic, "/tasks/"):
		var inner struct {
			ID          string `json:"id"`
			ContainerID string `json:"container_id"`
		}
		if json.Unmarshal([]byte(event.Event), &inner) != nil {
			return ""
		}
		if inner.ContainerID != "" {
			return inner.ContainerID
		}
		return inner.ID
	}
	return ""
}
