// Package btprofile switches Bluetooth audio cards to a headset profile with
// a microphone while recording and restores the previous profile afterward.
package btprofile

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const restoreTimeout = 5 * time.Second

var profileMeta = regexp.MustCompile(`\(sinks: (\d+), sources: (\d+), priority: (-?\d+), available: (yes|no)\)$`)

// Manager prepares Bluetooth audio cards for microphone capture through
// PulseAudio/PipeWire's pactl command.
type Manager struct {
	run func(ctx context.Context, args ...string) (string, error)
}

// New returns a profile manager that uses pactl from PATH.
func New() *Manager {
	return &Manager{run: runPactl}
}

// Prepare ensures the Bluetooth card backing input is in a profile with an
// input source. An empty input (or "default"/"pipewire") uses the default
// PulseAudio/PipeWire source; another input is matched against source names
// and descriptions, including PortAudio device names. Non-Bluetooth inputs
// and cards that already expose a source are left untouched.
//
// The returned cleanup restores the previous card profile. When no profile
// switch is needed, cleanup is a no-op.
func (m *Manager) Prepare(ctx context.Context, input string) (func() error, error) {
	source, err := m.sourceFor(ctx, input)
	if err != nil || source == "" {
		// pactl or a PulseAudio/PipeWire server may not be available; audio
		// capture still has a chance to work through another backend.
		return noop, nil
	}
	cardName := cardNameForSource(source)
	if cardName == "" {
		return noop, nil
	}
	cards, err := m.cards(ctx)
	if err != nil {
		return nil, err
	}
	card, ok := findCard(cards, cardName)
	if !ok {
		return noop, nil
	}
	if activeProfileHasSource(card) {
		return noop, nil
	}
	target, ok := chooseHeadsetProfile(card)
	if !ok {
		return nil, fmt.Errorf("Bluetooth card %s has no available profile with a microphone", card.Name)
	}
	original := card.ActiveProfile
	if _, err := m.run(ctx, "set-card-profile", card.Name, target.Name); err != nil {
		return nil, fmt.Errorf("switch Bluetooth card %s to profile %s: %w", card.Name, target.Name, err)
	}
	return func() error {
		if original == "" || strings.EqualFold(original, target.Name) {
			return nil
		}
		restoreCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), restoreTimeout)
		defer cancel()
		if _, err := m.run(restoreCtx, "set-card-profile", card.Name, original); err != nil {
			return fmt.Errorf("restore Bluetooth card %s to profile %s: %w", card.Name, original, err)
		}
		return nil
	}, nil
}

func noop() error { return nil }

func runPactl(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "pactl", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("pactl %s: %w: %s", strings.Join(args, " "), err, msg)
		}
		return "", fmt.Errorf("pactl %s: %w", strings.Join(args, " "), err)
	}
	return stdout.String(), nil
}

type source struct {
	Name        string
	Description string
}

func (m *Manager) sourceFor(ctx context.Context, input string) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" || strings.EqualFold(input, "default") ||
		strings.EqualFold(input, "pipewire") || strings.EqualFold(input, "sysdefault") {
		out, err := m.run(ctx, "get-default-source")
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(out), nil
	}
	out, err := m.run(ctx, "list", "sources")
	if err != nil {
		return "", err
	}
	sources := parseSources(out)
	for _, src := range sources {
		if strings.EqualFold(src.Name, input) {
			return src.Name, nil
		}
	}
	for _, src := range sources {
		if strings.EqualFold(strings.TrimSpace(src.Description), input) {
			return src.Name, nil
		}
	}
	lower := strings.ToLower(input)
	var matches []source
	for _, src := range sources {
		if strings.Contains(strings.ToLower(src.Name), lower) ||
			strings.Contains(strings.ToLower(src.Description), lower) {
			matches = append(matches, src)
		}
	}
	if len(matches) == 0 {
		return "", nil
	}
	for _, src := range matches {
		if strings.HasPrefix(src.Name, "bluez_input.") {
			return src.Name, nil
		}
	}
	for _, src := range matches {
		if !strings.Contains(src.Name, ".monitor") {
			return src.Name, nil
		}
	}
	return matches[0].Name, nil
}

func parseSources(text string) []source {
	var sources []source
	var current *source
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Source #") {
			sources = append(sources, source{})
			current = &sources[len(sources)-1]
			continue
		}
		if current == nil {
			continue
		}
		switch {
		case strings.HasPrefix(trimmed, "Name: "):
			current.Name = strings.TrimSpace(strings.TrimPrefix(trimmed, "Name: "))
		case strings.HasPrefix(trimmed, "Description: "):
			current.Description = strings.TrimSpace(strings.TrimPrefix(trimmed, "Description: "))
		}
	}
	return sources
}

func cardNameForSource(name string) string {
	if !strings.HasPrefix(name, "bluez_input.") {
		return ""
	}
	suffix := strings.TrimPrefix(name, "bluez_input.")
	return "bluez_card." + strings.ReplaceAll(suffix, ":", "_")
}

type profile struct {
	Name      string
	Sources   int
	Priority  int
	Available bool
}

type card struct {
	Name          string
	ActiveProfile string
	Profiles      []profile
}

func (m *Manager) cards(ctx context.Context) ([]card, error) {
	out, err := m.run(ctx, "list", "cards")
	if err != nil {
		return nil, fmt.Errorf("list audio cards: %w", err)
	}
	return parseCards(out), nil
}

func parseCards(text string) []card {
	var cards []card
	var current *card
	inProfiles := false
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "Card #") {
			cards = append(cards, card{})
			current = &cards[len(cards)-1]
			inProfiles = false
			continue
		}
		if current == nil {
			continue
		}
		if inProfiles && !strings.HasPrefix(line, "\t\t") {
			inProfiles = false
		}
		switch {
		case strings.HasPrefix(trimmed, "Name: ") && !inProfiles:
			current.Name = strings.TrimSpace(strings.TrimPrefix(trimmed, "Name: "))
		case strings.HasPrefix(trimmed, "Profiles:"):
			inProfiles = true
		case strings.HasPrefix(trimmed, "Active Profile: "):
			inProfiles = false
			current.ActiveProfile = strings.TrimSpace(strings.TrimPrefix(trimmed, "Active Profile: "))
		case inProfiles:
			if p, ok := parseProfile(trimmed); ok {
				current.Profiles = append(current.Profiles, p)
			}
		}
	}
	return cards
}

func parseProfile(line string) (profile, bool) {
	sep := strings.Index(line, ": ")
	if sep <= 0 {
		return profile{}, false
	}
	name := line[:sep]
	meta := profileMeta.FindStringSubmatch(line[sep+2:])
	if meta == nil {
		return profile{}, false
	}
	sources, err := strconv.Atoi(meta[2])
	if err != nil {
		return profile{}, false
	}
	priority, err := strconv.Atoi(meta[3])
	if err != nil {
		return profile{}, false
	}
	return profile{
		Name:      name,
		Sources:   sources,
		Priority:  priority,
		Available: meta[4] == "yes",
	}, true
}

func normalizeCardName(name string) string {
	return strings.ToLower(strings.ReplaceAll(name, ":", "_"))
}

func findCard(cards []card, name string) (card, bool) {
	want := normalizeCardName(name)
	for _, c := range cards {
		if normalizeCardName(c.Name) == want {
			return c, true
		}
	}
	return card{}, false
}

func activeProfileHasSource(c card) bool {
	for _, p := range c.Profiles {
		if p.Name == c.ActiveProfile {
			return p.Sources > 0
		}
	}
	lower := strings.ToLower(c.ActiveProfile)
	return strings.Contains(lower, "headset") || strings.Contains(lower, "handsfree")
}

func chooseHeadsetProfile(c card) (profile, bool) {
	var candidates []profile
	for _, p := range c.Profiles {
		if p.Available && p.Sources > 0 {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) == 0 {
		return profile{}, false
	}
	best := candidates[0]
	for _, p := range candidates[1:] {
		if betterProfile(p, best) {
			best = p
		}
	}
	return best, true
}

func betterProfile(a, b profile) bool {
	ah := isHeadsetProfile(a.Name)
	bh := isHeadsetProfile(b.Name)
	if ah != bh {
		return ah
	}
	ac := strings.Contains(strings.ToLower(a.Name), "cvsd")
	bc := strings.Contains(strings.ToLower(b.Name), "cvsd")
	if ac != bc {
		return !ac
	}
	if a.Priority != b.Priority {
		return a.Priority > b.Priority
	}
	return a.Name < b.Name
}

func isHeadsetProfile(name string) bool {
	lower := strings.ToLower(name)
	return strings.Contains(lower, "headset") || strings.Contains(lower, "handsfree")
}
