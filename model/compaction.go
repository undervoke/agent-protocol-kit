package model

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/undervoke/agent-protocol-kit/session"
	"github.com/undervoke/agent-protocol-kit/tool"
)

// CompactionQuery asks about one model on the launch described by Query.
type CompactionQuery struct {
	Query // Dir, Env and Args as for List; Windows is unused.
	// Model needs its ID and, for Pi, its ContextWindow from List.
	Model Model
	// AllowProvider lets APK start Claude Code, which contacts the user's
	// provider. It sends no prompt and counts no tokens.
	AllowProvider bool
}

// CompactionStart reports where a fresh session starts to compact by itself
// without a target from CompactAt, in the same tokens as Compaction.Starts.
// It returns nil when unknown, including when automatic compaction is off.
//
// Pi starts one offline process. Extensions named in Args still run.
// Claude Code starts one process only with AllowProvider. A large first
// turn can raise its threshold. It is unknown with a percentage override, and
// after about 5 seconds for a model on its default window without a lower one
// ahead, such as claude-opus-4-6: that may be an answer from too early.
// Other harnesses return nil without starting a process.
func CompactionStart(ctx context.Context, surface session.Surface, q CompactionQuery) (*int, error) {
	probe := adapters[surface.Harness()].starts
	// Capabilities tells a misspelled surface from one that does not tell.
	if _, err := surface.Capabilities(""); err != nil || probe == nil {
		return nil, err
	}
	starts, err := probe(ctx, q)
	if err != nil || starts <= 0 {
		return nil, err
	}
	return &starts, nil
}

// Scope is what a target applies to.
type Scope struct {
	// Launch is one start of the harness, instead of a setting that stays.
	Launch bool `json:"launch"`
	// Model is the ID of one model, as in Model.ID, or "" for every model.
	Model string `json:"model"`
	// Provider is that of the model, as in Model.Provider: for Hermes Agent only.
	Provider string `json:"provider,omitempty"`
}

// Target is the window that a harness should count against, and how much of it
// should stay free. The harness should start to compact by itself at
// Window * (100 - Buffer) / 100 tokens.
//
// That is no limit: a tool result or a prompt can take the context far beyond it
// before the harness checks. What the harness keeps beside the summary counts
// again, so a low target is either missed or met anew with every request.
type Target struct {
	// Window is the configured window to set, in tokens. APK does not know the
	// maximum context, which is what the model can really take, so the caller has
	// to stay within it. 0 leaves the windows as they are and sets the buffer
	// alone: only for every model, where a harness has no window for all of them.
	Window int `json:"window"`
	// Buffer is the percent of the configured window that stays free, 1 to 99.
	Buffer int   `json:"buffer"`
	Scope  Scope `json:"scope"`
}

// start is where the target asks to compact.
func (t Target) start() int { return t.Window * (100 - t.Buffer) / 100 }

// Checkpoint is when a harness compares the context with the target.
type Checkpoint string

const (
	// BeforeRequest is before each request to the model, also between the tool
	// calls of a turn.
	BeforeRequest Checkpoint = "before_request"
	// AfterTurn is when a turn ended, before there is another prompt.
	AfterTurn Checkpoint = "after_turn"
)

// Deviation is a way in which a harness does not follow a target.
type Deviation string

const (
	// FixedBuffer keeps the same number of tokens free, whatever the buffer.
	FixedBuffer Deviation = "fixed_buffer"
	// LatestStart starts earlier than asked, at the latest point of the harness.
	LatestStart Deviation = "latest_start"
	// EarliestStart starts later than asked, at the earliest point of the
	// harness, or has no plan because the window is below its smallest.
	EarliestStart Deviation = "earliest_start"
	// OutputReserved takes the room for an answer off the window first.
	OutputReserved Deviation = "output_reserved"
	// Rounded starts a little off the target, because the plan has whole percents
	// of something else than the window.
	Rounded Deviation = "rounded"
	// LaunchOnly has a plan for one launch instead of a setting that stays.
	LaunchOnly Deviation = "launch_only"

	// SettingOnly has no plan, because only a setting that stays can do it.
	SettingOnly Deviation = "setting_only"
	// EveryModelOnly has no plan, because it would count for every model.
	EveryModelOnly Deviation = "every_model_only"
	// ModelOnly has no plan, because it takes a target for one model only.
	ModelOnly Deviation = "model_only"
	// NoOption has no plan, because the harness has no option for the target.
	NoOption Deviation = "no_option"
)

// Compaction is how a surface can meet a target.
type Compaction struct {
	Settings []tool.Setting `json:"settings,omitempty"`
	// Shared are settings that the plan for one model needs too, but that count
	// for every model. Plans with the same buffer have the same ones.
	Shared []tool.Setting    `json:"shared,omitempty"`
	Args   []string          `json:"args,omitempty"` // options to launch with
	Env    map[string]string `json:"env,omitempty"`  // variables to launch with
	// Scope is what the values above, except Shared, apply to: that of the
	// target, or one launch where a surface has no setting that stays.
	Scope Scope `json:"scope"`
	// Starts is the number of tokens where compaction starts with them, by what
	// the last answer reports, cached tokens and output included, and the
	// estimate of the harness for what came after it. It is 0 without a plan, and
	// without Target.Window, because each model then starts by its own window.
	Starts int `json:"starts"`
	// Deviations tell how that differs from the target. Without any, the harness
	// follows it.
	Deviations []Deviation  `json:"deviations,omitempty"`
	Checks     []Checkpoint `json:"checks,omitempty"`
	Needs      []string     `json:"needs,omitempty"`  // conditions the caller has to meet
	Limits     []string     `json:"limits,omitempty"` // what stays without guarantee
}

// CompactAt converts a target. It writes and starts nothing.
func CompactAt(surface session.Surface, t Target) (Compaction, error) {
	supports, err := surface.Capabilities("")
	if err != nil {
		return Compaction{}, err
	}
	if _, err := provider(surface, t.Scope.Provider, Model{}); err != nil {
		return Compaction{}, err
	}
	// A buffer that was left out would make a harness start when the window is
	// full, and a window that was left out with every request. Delete when callers
	// can no longer pass numbers from a file or a request.
	if t.Buffer < 1 || t.Buffer > 99 {
		return Compaction{}, fmt.Errorf("a buffer of %d%% is not between 1 and 99", t.Buffer)
	}
	every := t.Scope.Model == "" && !t.Scope.Launch
	if t.Window < 0 || t.Window == 0 && !every {
		return Compaction{}, fmt.Errorf("%d tokens is no window", t.Window)
	}
	a := adapters[surface.Harness()]
	if a.compactAt == nil {
		return noCompaction(NoOption, "%s compacts by itself, and has no option for where", surface), nil
	}
	if kind, only := wider(supports, t.Scope); kind != "" {
		return noCompaction(kind, "%s has this only as %s; ask for that scope to use it", surface, only), nil
	}
	if every && a.bufferAlone != (t.Window == 0) {
		if a.bufferAlone {
			return noCompaction(ModelOnly, "%s has no window for every model; ask for one model, or for the buffer without a window", surface), nil
		}
		return Compaction{}, fmt.Errorf("%s takes no buffer without a window", surface)
	}
	return a.compactAt(t), nil
}

func noCompaction(kind Deviation, format string, args ...any) Compaction {
	return Compaction{Deviations: []Deviation{kind}, Limits: []string{fmt.Sprintf(format, args...)}}
}

// wider names what a surface has when none of it is for the scope that was asked
// for.
func wider(supports session.Capabilities, asked Scope) (Deviation, string) {
	const protocol = "auto_compaction"
	launch, model := supports.Supports(protocol, "launch"), supports.Supports(protocol, "model")
	switch {
	case launch && asked.Model != "" && (asked.Launch || !model):
		return EveryModelOnly, "an option for one launch, for every model that it uses"
	case launch:
		return "", ""
	case asked.Launch:
		return SettingOnly, "a setting that stays"
	case asked.Model != "" && !model:
		return EveryModelOnly, "a setting that stays, for every model"
	case asked.Model == "" && !supports.Supports(protocol, "every_model"):
		return ModelOnly, "a setting for one model"
	}
	return "", ""
}

// deviates moves the start to where the harness puts it instead.
func (c *Compaction) deviates(kind Deviation, starts int, limit string) {
	c.Starts = starts
	if !slices.Contains(c.Deviations, kind) {
		c.Deviations = append(c.Deviations, kind)
	}
	c.Limits = append(c.Limits, limit)
}

const (
	// claudeSummary is what Claude Code takes off the window it is given before
	// it counts a percent of it: the room for the summary. Measured on 2.1.358,
	// and not in its documentation.
	claudeSummary = 20000
	// claudeReserve is what it keeps free in any case.
	claudeReserve = claudeSummary + 13000
	// claudeLeast is the smallest window that it takes.
	claudeLeast = 100000
)

func claudeCompaction(t Target) Compaction {
	if t.Scope.Model == "default" {
		return noCompaction(NoOption, `Claude Code keeps no setting for "default"; name the model that it stands for`)
	}
	c := Compaction{Scope: t.Scope, Starts: t.start(), Checks: []Checkpoint{BeforeRequest},
		Needs: []string{"autoCompactEnabled is not false and DISABLE_AUTO_COMPACT is not set"},
		Limits: []string{"starts up to 20000 tokens later for a model whose answers are limited to fewer than 20000 tokens",
			"Claude Code takes the window of the model where that is smaller"}}
	if t.Scope.Launch {
		c.claudeLaunch(t)
		return c
	}
	window := t.Window
	if window < claudeLeast {
		window = claudeLeast
		c.deviates(EarliestStart, window-claudeReserve, "Claude Code takes no window below 100000 tokens, which starts at 67000")
	}
	if c.Starts != window-claudeReserve {
		c.deviates(FixedBuffer, window-claudeReserve, "Claude Code keeps 33000 tokens of the window free, whatever the buffer")
	}
	c.Needs = append(c.Needs, claudeUnset, "no launch has --autocompact, which counts more")
	key := []string{"autoCompactWindow"}
	if t.Scope.Model == "" {
		c.Limits = append(c.Limits, "the one that modelSettings has for a model, where /autocompact saves it, counts more")
	} else {
		key = []string{"modelSettings", t.Scope.Model, "autoCompactWindow"}
	}
	c.Settings = []tool.Setting{{File: "settings", Key: key, Value: window}}
	return c
}

const (
	claudePercent = "CLAUDE_AUTOCOMPACT_PCT_OVERRIDE"
	claudeUnset   = "CLAUDE_CODE_AUTO_COMPACT_WINDOW and " + claudePercent + " are not set, also not by the env of a settings file, because both count more"
)

// claudeLaunch sets the window with an option, and a buffer above what Claude
// Code keeps free anyway with a variable. As a setting that variable would count
// for every model, and its percent fits one window only.
func (c *Compaction) claudeLaunch(t Target) {
	window := max(t.Window, claudeLeast)
	c.Args = []string{"--autocompact", strconv.Itoa(window)}
	if latest := window - claudeReserve; t.start() >= latest {
		c.Needs = append(c.Needs, claudeUnset)
		if t.start() > latest {
			c.deviates(LatestStart, latest, "Claude Code starts no later than 33000 tokens before the end of the window")
		}
		return
	}
	// Rounded down, so that no less than the buffer stays free.
	percent := max(t.start()*100/(window-claudeSummary), 1)
	c.Env = map[string]string{claudePercent: strconv.Itoa(percent)}
	c.Needs = append(c.Needs, "CLAUDE_CODE_AUTO_COMPACT_WINDOW is not set, and the env of a settings file sets neither it nor "+claudePercent+", because these count more")
	c.Limits = append(c.Limits, "the percent counts from 20000 tokens below the window, as measured on Claude Code 2.1.358 and not documented",
		"the percent also counts for the subagents of the launch",
		"session.ContextUsage does not see the percent, and tells 33000 tokens below the window for where compaction starts")
	if t.Window < claudeLeast {
		c.Limits = append(c.Limits, "Claude Code takes no window below 100000 tokens, so this sets that one, with a percent that starts where the target asks")
	}
	if starts := (window - claudeSummary) * percent / 100; starts != t.start() {
		c.deviates(Rounded, starts, "Claude Code is given whole percents only")
	}
}

func codexCompaction(t Target) Compaction {
	c := Compaction{Starts: t.start(), Checks: []Checkpoint{BeforeRequest},
		Limits: []string{"checked on the App Server of the bundled CLI; when Codex Desktop reads the settings is unknown",
			"Codex Desktop takes the largest window that its catalog has for a model where that is smaller"}}
	// Only for the scope total. With body_after_prefix Codex counts from the end
	// of the first request on, and has no such limit.
	if most := t.Window * 9 / 10; c.Starts > most {
		c.deviates(LatestStart, most, "Codex Desktop starts no later than at 90% of the window")
	}
	c.Settings = []tool.Setting{{File: "settings", Key: []string{"model_context_window"}, Value: t.Window},
		{File: "settings", Key: []string{"model_auto_compact_token_limit"}, Value: c.Starts},
		{File: "settings", Key: []string{"model_auto_compact_token_limit_scope"}, Value: "total"}}
	return c
}

func openCodeCompaction(t Target) Compaction {
	c := Compaction{Scope: t.Scope, Starts: t.start(), Checks: []Checkpoint{BeforeRequest},
		Needs:  []string{"compaction.auto is not false"},
		Limits: []string{"OpenCode writes the summary ahead, up to 60000 tokens earlier, unless compaction.background is false"}}
	buffer := []tool.Setting{{File: "settings", Key: []string{"compaction", "buffer"}, Value: fmt.Sprintf("%d%%", t.Buffer)}}
	if t.Scope.Model == "" {
		c.Settings = buffer
		return c
	}
	provider, model, _ := strings.Cut(t.Scope.Model, "/")
	// OpenCode would add a model without a name to the settings of the user.
	// Delete when Scope holds the provider by itself.
	if provider == "" || model == "" {
		return noCompaction(NoOption, "OpenCode names a model as provider/model, not as %q", t.Scope.Model)
	}
	c.Settings = []tool.Setting{{File: "settings", Key: []string{"providers", provider, "models", model, "limit", "input"}, Value: t.Window}}
	c.Shared = buffer
	c.Needs = append(c.Needs, "OpenCode offers the model, because the setting adds one that it does not know")
	c.Limits = append(c.Limits, "OpenCode does not follow a window above the context limit that it has for the model",
		"OpenCode shows the use of the context against the window that this sets")
	return c
}

func piCompaction(t Target) Compaction {
	provider, model, _ := strings.Cut(t.Scope.Model, "/")
	// Pi would ignore it without a word. Delete when Scope holds the provider by
	// itself.
	if provider == "" || model == "" {
		return noCompaction(NoOption, "Pi names a model as provider/model, not as %q", t.Scope.Model)
	}
	return Compaction{Scope: t.Scope, Starts: t.start(), Checks: []Checkpoint{BeforeRequest, AfterTurn},
		// Pi takes only tokens for what stays free.
		Settings: []tool.Setting{{File: "models", Key: []string{"providers", provider, "modelOverrides", model, "contextWindow"}, Value: t.Window},
			{File: "settings", Key: []string{"compaction", "modelOverrides", t.Scope.Model, "reserveTokens"}, Value: t.Window - t.start()}},
		Needs:  []string{"compaction.enabled is not false", "Pi offers the model, because it ignores the window of one that it does not know"},
		Limits: []string{"Pi compacts nothing while the context has fewer recent tokens than compaction.keepRecentTokens, by default 20000"}}
}

func antigravityCompaction(t Target) Compaction {
	c := Compaction{Scope: Scope{Launch: true}, Starts: t.start(), Checks: []Checkpoint{BeforeRequest},
		Limits: []string{"whether the variable reaches a shared server of agy that runs already is unknown",
			"Antigravity has no option for the window, and ignores a start above that of the model"}}
	if !t.Scope.Launch {
		c.deviates(LaunchOnly, c.Starts, "Antigravity has this only as a variable for one launch")
	}
	if c.Starts < 20000 {
		c.deviates(EarliestStart, 20000, "Antigravity fails every turn with a start below about 16000 tokens, so this keeps to 20000")
	}
	// It takes a percent too, but of the window that its service has for the
	// model, not of the one in the target.
	c.Env = map[string]string{"AGY_CLI_AUTO_COMPACT_OVERRIDE": strconv.Itoa(c.Starts)}
	return c
}
