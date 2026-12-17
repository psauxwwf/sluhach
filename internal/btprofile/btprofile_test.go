package btprofile

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const sourcesWithBluetooth = `Source #53
	State: SUSPENDED
	Name: alsa_output.pci-0000_08_00.4.iec958-stereo.monitor
	Description: Monitor of Starship/Matisse HD Audio Controller Digital Stereo (IEC958)
	Monitor of Sink: alsa_output.pci-0000_08_00.4.iec958-stereo
Source #54
	State: SUSPENDED
	Name: alsa_input.pci-0000_08_00.4.analog-stereo
	Description: Starship/Matisse HD Audio Controller Analog Stereo
Source #1328
	State: SUSPENDED
	Name: bluez_input.2C:BE:EE:5D:15:98
	Description: Nothing Ear (3)
Source #1330
	State: SUSPENDED
	Name: bluez_output.2C_BE_EE_5D_15_98.1.monitor
	Description: Monitor of Nothing Ear (3)
`

const a2dpCards = `Card #45
	Name: alsa_card.pci-0000_08_00.4
	Profiles:
		output:iec958-stereo+input:analog-stereo: Digital Stereo (IEC958) Output + Analog Stereo Input (sinks: 1, sources: 1, priority: 6565, available: yes)
	Active Profile: output:iec958-stereo+input:analog-stereo
Card #1326
	Name: bluez_card.2C_BE_EE_5D_15_98
	Profiles:
		off: Off (sinks: 0, sources: 0, priority: 0, available: yes)
		a2dp-sink-sbc: High Fidelity Playback (A2DP Sink, codec SBC) (sinks: 1, sources: 0, priority: 132, available: yes)
		a2dp-sink: High Fidelity Playback (A2DP Sink, codec AAC) (sinks: 1, sources: 0, priority: 133, available: yes)
		headset-head-unit-cvsd: Headset Head Unit (HSP/HFP, codec CVSD) (sinks: 1, sources: 1, priority: 5, available: yes)
		headset-head-unit: Headset Head Unit (HSP/HFP, codec MSBC) (sinks: 1, sources: 1, priority: 6, available: yes)
	Active Profile: a2dp-sink
	Ports:
		headset-output: Headphones (type: Headset, priority: 0, latency offset: 0 usec, available)
`

type fakeRunner struct {
	calls []string
	reply func(args []string) (string, error)
}

func (f *fakeRunner) run(_ context.Context, args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	if f.reply == nil {
		return "", nil
	}
	return f.reply(args)
}

func (f *fakeRunner) manager() *Manager {
	return &Manager{
		opts: Options{
			Enabled:         true,
			Command:         "pactl",
			SourcePrefix:    "bluez_input.",
			CardPrefix:      "bluez_card.",
			DefaultSources:  []string{"default", "pipewire", "sysdefault"},
			HeadsetProfiles: []string{"headset-head-unit", "headset-head-unit-cvsd"},
		},
		run: f.run,
	}
}

func TestPrepareSwitchesA2DPToHeadsetAndRestores(t *testing.T) {
	runner := &fakeRunner{}
	runner.reply = func(args []string) (string, error) {
		switch strings.Join(args, " ") {
		case "get-default-source":
			return "bluez_input.2C:BE:EE:5D:15:98\n", nil
		case "list cards":
			return a2dpCards, nil
		default:
			return "", nil
		}
	}
	cleanup, err := runner.manager().Prepare(context.Background(), "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	wantCalls := []string{
		"get-default-source",
		"list cards",
		"set-card-profile bluez_card.2C_BE_EE_5D_15_98 headset-head-unit",
	}
	if strings.Join(runner.calls, "\n") != strings.Join(wantCalls, "\n") {
		t.Fatalf("calls = %q, want %q", runner.calls, wantCalls)
	}
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	want := "set-card-profile bluez_card.2C_BE_EE_5D_15_98 a2dp-sink"
	if got := runner.calls[len(runner.calls)-1]; got != want {
		t.Fatalf("restore call = %q, want %q", got, want)
	}
}

func TestPrepareSelectsBluetoothSourceByDescription(t *testing.T) {
	runner := &fakeRunner{}
	runner.reply = func(args []string) (string, error) {
		switch strings.Join(args, " ") {
		case "list sources":
			return sourcesWithBluetooth, nil
		case "list cards":
			return a2dpCards, nil
		default:
			return "", nil
		}
	}
	cleanup, err := runner.manager().Prepare(context.Background(), "Nothing Ear (3)")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(runner.calls) < 3 || runner.calls[2] != "set-card-profile bluez_card.2C_BE_EE_5D_15_98 headset-head-unit" {
		t.Fatalf("calls = %q", runner.calls)
	}
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
}

func TestPrepareLeavesNonBluetoothInputUntouched(t *testing.T) {
	runner := &fakeRunner{}
	runner.reply = func(args []string) (string, error) {
		if strings.Join(args, " ") == "list sources" {
			return sourcesWithBluetooth, nil
		}
		return "", nil
	}
	cleanup, err := runner.manager().Prepare(context.Background(), "Starship/Matisse HD Audio Controller Analog Stereo")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(runner.calls) != 1 || runner.calls[0] != "list sources" {
		t.Fatalf("calls = %q, want only list sources", runner.calls)
	}
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("cleanup made calls: %q", runner.calls)
	}
}

func TestPrepareNoopWhenCardAlreadyHasSource(t *testing.T) {
	cards := strings.Replace(a2dpCards, "Active Profile: a2dp-sink", "Active Profile: headset-head-unit", 1)
	runner := &fakeRunner{}
	runner.reply = func(args []string) (string, error) {
		switch strings.Join(args, " ") {
		case "get-default-source":
			return "bluez_input.2C:BE:EE:5D:15:98", nil
		case "list cards":
			return cards, nil
		default:
			return "", nil
		}
	}
	cleanup, err := runner.manager().Prepare(context.Background(), "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("calls = %q, want discovery only", runner.calls)
	}
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
}

func TestPrepareNoopWithoutPactl(t *testing.T) {
	runner := &fakeRunner{reply: func([]string) (string, error) {
		return "", errors.New("pactl not found")
	}}
	cleanup, err := runner.manager().Prepare(context.Background(), "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if cleanup == nil {
		t.Fatal("cleanup is nil")
	}
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
}

func TestPrepareReportsSwitchFailure(t *testing.T) {
	runner := &fakeRunner{}
	runner.reply = func(args []string) (string, error) {
		switch strings.Join(args, " ") {
		case "get-default-source":
			return "bluez_input.2C:BE:EE:5D:15:98", nil
		case "list cards":
			return a2dpCards, nil
		default:
			return "", errors.New("switch failed")
		}
	}
	cleanup, err := runner.manager().Prepare(context.Background(), "")
	if err == nil || !strings.Contains(err.Error(), "switch failed") {
		t.Fatalf("err = %v, want switch failed", err)
	}
	if cleanup != nil {
		t.Fatal("cleanup returned on error")
	}
}

func TestPrepareReportsMissingHeadsetProfile(t *testing.T) {
	cards := `Card #1326
	Name: bluez_card.2C_BE_EE_5D_15_98
	Profiles:
		a2dp-sink: High Fidelity Playback (A2DP Sink) (sinks: 1, sources: 0, priority: 133, available: yes)
	Active Profile: a2dp-sink
`
	runner := &fakeRunner{}
	runner.reply = func(args []string) (string, error) {
		switch strings.Join(args, " ") {
		case "get-default-source":
			return "bluez_input.2C:BE:EE:5D:15:98", nil
		case "list cards":
			return cards, nil
		default:
			return "", nil
		}
	}
	if _, err := runner.manager().Prepare(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "no available profile") {
		t.Fatalf("err = %v, want no available profile", err)
	}
}

func TestPrepareDisabledSkipsPactl(t *testing.T) {
	runner := &fakeRunner{}
	m := &Manager{
		opts: Options{
			Enabled:      false,
			Command:      "pactl",
			SourcePrefix: "bluez_input.",
			CardPrefix:   "bluez_card.",
		},
		run: runner.run,
	}
	cleanup, err := m.Prepare(context.Background(), "")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("calls = %q, want none", runner.calls)
	}
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if len(runner.calls) != 0 {
		t.Fatalf("cleanup calls = %q, want none", runner.calls)
	}
}

func TestPrepareUsesConfiguredPrefixesAndProfiles(t *testing.T) {
	runner := &fakeRunner{}
	runner.reply = func(args []string) (string, error) {
		switch strings.Join(args, " ") {
		case "get-default-source":
			return "bt_src.AA:BB:CC:DD:EE:FF\n", nil
		case "list cards":
			return `Card #1
	Name: bt_card.AA_BB_CC_DD_EE_FF
	Profiles:
		low: Low (sinks: 1, sources: 1, priority: 1, available: yes)
		hfp: Preferred HFP (sinks: 1, sources: 1, priority: 2, available: yes)
		hsp: Backup HSP (sinks: 1, sources: 1, priority: 99, available: yes)
	Active Profile: a2dp
`, nil
		default:
			return "", nil
		}
	}
	m := &Manager{
		opts: Options{
			Enabled:         true,
			Command:         "custom-pactl",
			SourcePrefix:    "bt_src.",
			CardPrefix:      "bt_card.",
			DefaultSources:  []string{"default", "bt-default"},
			HeadsetProfiles: []string{"hfp", "hsp"},
		},
		run: runner.run,
	}
	cleanup, err := m.Prepare(context.Background(), "bt-default")
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(runner.calls) < 3 || runner.calls[2] != "set-card-profile bt_card.AA_BB_CC_DD_EE_FF hfp" {
		t.Fatalf("calls = %q", runner.calls)
	}
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
}
