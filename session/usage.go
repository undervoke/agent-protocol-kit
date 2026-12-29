package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"time"
)

// ContextUsage is how full the context of a session is, as its harness counts
// it. A number that the harness does not tell is nil, never 0.
type ContextUsage struct {
	Surface Surface      `json:"surface"`
	Outcome UsageOutcome `json:"outcome"`
	// Reason tells why a surface or a session cannot tell its usage.
	Reason string `json:"reason,omitempty"`
	// Model is the one that the numbers belong to, by the name its harness has
	// for it.
	Model string `json:"model,omitempty"`
	// Used is the tokens in the context. It is nil before the first answer of the
	// model, and after a compaction until the next one unless the harness then has
	// an estimate.
	Used       *int        `json:"used,omitempty"`
	UsedSource UsageSource `json:"used_source,omitempty"`
	// Window is the context window of the model.
	Window *int `json:"window,omitempty"`
	// CompactWindow is what the harness measures against instead of Window when
	// it is to compact earlier. Where it is set, it is the full mark of the
	// harness's own meter.
	CompactWindow *int `json:"compact_window,omitempty"`
	// CompactsAt is the number of tokens where the harness starts to compact by
	// itself.
	CompactsAt       *int        `json:"compacts_at,omitempty"`
	CompactsAtSource UsageSource `json:"compacts_at_source,omitempty"`
	AutoCompact      AutoCompact `json:"auto_compact,omitempty"`
	// MeasuredAt is when the session answered, or last wrote what this was read
	// from.
	MeasuredAt time.Time `json:"measured_at,omitzero"`
}

type UsageOutcome string

const (
	UsageRead UsageOutcome = "read"
	// UsageUnsupported is also the outcome for a session without the current
	// adapter, which Reason names.
	UsageUnsupported UsageOutcome = "unsupported"
)

// UsageSource tells where a number comes from. It is empty when the harness does
// not tell a count of the provider from its own.
type UsageSource string

const (
	// SourceProvider is the count of the last answer, which the harness can have
	// extended by an estimate of what came after it.
	SourceProvider UsageSource = "provider"
	SourceEstimate UsageSource = "estimate" // by the harness alone
	SourceReported UsageSource = "reported" // by the harness, as what it goes by
	// SourceDerived is worked out by APK from the settings of the harness, whose rules
	// can have more to them.
	SourceDerived UsageSource = "derived"
)

// AutoCompact tells whether the harness compacts by itself.
type AutoCompact string

const (
	AutoCompactOn      AutoCompact = "on"
	AutoCompactOff     AutoCompact = "off"
	AutoCompactUnknown AutoCompact = "unknown"
)

// reading is what an adapter finds, with 0 for what the harness does not tell.
type reading struct {
	Model         string
	Used          int
	UsedSource    UsageSource
	Window        int
	CompactWindow int
	CompactsAt    int
	StartSource   UsageSource
	AutoCompact   AutoCompact
	MeasuredAt    time.Time
}

// meters read the usage of a session of each interactive surface that tells it.
var meters = map[Surface]func(ctx context.Context, h Host, id string) (reading, error){
	OpenCode:       usageOpenCode,
	AntigravityCLI: usageAntigravity,
	ClaudeCode:     usageClaude,
	Pi:             usagePi,
	GrokCLI:        usageGrok,
	Hermes:         usageHermes,
}

// missingAdapter is why a session that lacks the current adapter cannot tell its
// usage.
type missingAdapter string

func (m missingAdapter) Error() string { return string(m) }

// ContextUsage tells how full the context of an interactive session is. It is
// cheap enough to poll: it starts no process, calls no model and changes nothing.
// It does not tell whether the session is open, which Running does.
func (h Host) ContextUsage(ctx context.Context, id Identity) (ContextUsage, error) {
	surface, err := id.surface()
	if err != nil {
		return ContextUsage{}, err
	}
	read := meters[surface]
	if read == nil {
		capabilities, _ := surface.Capabilities("")
		return ContextUsage{Surface: surface, Outcome: UsageUnsupported, Reason: capabilities.Find("context_usage", "used").Note}, nil
	}
	r, err := read(ctx, h, id.ID)
	if missing, ok := errors.AsType[missingAdapter](err); ok {
		return ContextUsage{Surface: surface, Outcome: UsageUnsupported, Reason: string(missing)}, nil
	} else if err != nil {
		return ContextUsage{}, fmt.Errorf("the context usage of %s %s: %w", id.Harness, id.ID, err)
	}
	return r.usage(surface), nil
}

func (r reading) usage(surface Surface) ContextUsage {
	u := ContextUsage{Surface: surface, Outcome: UsageRead, Model: r.Model, Used: known(r.Used), Window: known(r.Window),
		AutoCompact: cmp.Or(r.AutoCompact, AutoCompactUnknown), MeasuredAt: r.MeasuredAt.UTC()}
	if r.CompactWindow != r.Window {
		u.CompactWindow = known(r.CompactWindow)
	}
	if u.Used != nil {
		u.UsedSource = r.UsedSource
	}
	if r.CompactsAt > 0 && r.AutoCompact != AutoCompactOff {
		u.CompactsAt, u.CompactsAtSource = &r.CompactsAt, r.StartSource
	}
	return u
}

func known(tokens int) *int {
	if tokens <= 0 {
		return nil
	}
	return &tokens
}

// automatic names a setting that turns automatic compaction on or off.
func automatic(enabled bool) AutoCompact {
	if enabled {
		return AutoCompactOn
	}
	return AutoCompactOff
}
